package domain

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/record/sqlite"
)

type BotEdit struct {
	Name       string `db:"name"`
	WebhookURL string `db:"webhook_url"`
	Avatar     []byte
}

var ErrBot = errors.New("Provide a name and an optional HTTP or HTTPS webhook URL.")

func (edit BotEdit) valid() bool {
	if strings.TrimSpace(edit.Name) == "" {
		return false
	}
	if edit.WebhookURL == "" {
		return true
	}
	u, err := url.Parse(edit.WebhookURL)
	return err == nil && u.Hostname() != "" && (u.Scheme == "https" || u.Scheme == "http")
}

func activeBots() sqlite.Relation[User] {
	return Users.Where(Users.Role.Eq("bot"), Users.Status.Eq("active"))
}

func CreateBot(ctx context.Context, db *sql.DB, actor int64, edit BotEdit) error {
	return administer(ctx, db, actor, func(tx *sqlite.Tx) error {
		if !edit.valid() {
			return ErrBot
		}
		_, err := createBot(ctx, tx, edit)
		return err
	})
}

func createBot(ctx context.Context, tx *sqlite.Tx, edit BotEdit) (User, error) {
	// Bots cannot sign in. The authentication schema requires a unique address.
	input := Registration{Name: edit.Name, Avatar: edit.Avatar}
	bot, err := input.create(ctx, tx, rand.Text()+"@bots.invalid", "", "bot")
	if err != nil {
		return User{}, err
	}
	_, err = BotCredentials.Create(ctx, tx, BotCredentials.UserID.Set(bot.ID), BotCredentials.Token.Set(rand.Text()), BotCredentials.WebhookURL.Set(edit.WebhookURL))
	return bot, err
}

func changeBot(ctx context.Context, db *sql.DB, actor, id int64, change func(*sqlite.Tx, User) error) error {
	return administer(ctx, db, actor, func(tx *sqlite.Tx) error {
		bot, err := activeBots().Where(Users.ID.Eq(id)).First(ctx, tx)
		if err != nil {
			return err
		}
		return change(tx, bot)
	})
}

func UpdateBot(ctx context.Context, db *sql.DB, actor, id int64, edit BotEdit) error {
	return changeBot(ctx, db, actor, id, func(tx *sqlite.Tx, bot User) error {
		if !edit.valid() {
			return ErrBot
		}
		bot.Name = edit.Name
		if _, err := Users.Save(ctx, tx, bot); err != nil {
			return err
		}
		if err := saveAvatar(ctx, tx, id, edit.Avatar); err != nil {
			return err
		}
		_, err := BotCredentials.Update(ctx, tx, id, BotCredentials.WebhookURL.Set(edit.WebhookURL))
		return err
	})
}

func ResetBotKey(ctx context.Context, db *sql.DB, actor, id int64) error {
	return changeBot(ctx, db, actor, id, func(tx *sqlite.Tx, _ User) error {
		_, err := BotCredentials.Update(ctx, tx, id, BotCredentials.Token.Set(rand.Text()))
		return err
	})
}

func DeactivateBot(ctx context.Context, db *sql.DB, actor, id int64) error {
	return changeBot(ctx, db, actor, id, func(tx *sqlite.Tx, bot User) error {
		if _, err := BotCredentials.Where(BotCredentials.UserID.Eq(id)).DeleteAll(ctx, tx); err != nil {
			return err
		}
		return deactivate(ctx, tx, bot)
	})
}

func (c BotCredential) Key() string { return fmt.Sprintf("%d-%s", c.UserID, c.Token) }

func AuthenticateBot(ctx context.Context, db sqlite.DB, key string) (int64, error) {
	raw, token, _ := strings.Cut(strings.TrimSpace(key), "-")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || token == "" {
		return 0, ErrUnauthorized
	}
	var expected string
	err = sqlite.ScanRow(ctx, db, `SELECT token FROM bot_credentials JOIN users ON users.id=user_id
 WHERE user_id=? AND role='bot' AND status='active'`, []any{id}, &expected)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrUnauthorized
	}
	if err != nil {
		return 0, err
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
		return 0, ErrUnauthorized
	}
	return id, nil
}

type BotListing struct {
	ID                int64
	Name, Avatar, Key string
	Rooms             []BotRoom
}

type BotRoom struct {
	ID   int64
	Name string
}

const botAdministrator = `EXISTS(SELECT 1 FROM users WHERE id=? AND role='administrator' AND status='active')`

// BotDirectory reads keys and their non-direct destinations in the same
// snapshot as the administrator check. A bot can have no shared rooms.
func BotDirectory(ctx context.Context, db *sql.DB, actor int64) ([]BotListing, error) {
	rows, err := db.QueryContext(ctx, `SELECT u.id,u.name,b.token,`+avatarFields+`,coalesce(r.id,0),coalesce(r.name,'')
 FROM users u JOIN bot_credentials b ON b.user_id=u.id `+avatarJoins+`
 LEFT JOIN (memberships m JOIN rooms r ON m.room_id=r.id AND r.type<>?) ON m.user_id=u.id
 WHERE u.status='active' AND u.role='bot'
 AND `+botAdministrator+`
 ORDER BY lower(u.name),u.id,lower(r.name),r.id`, Direct, actor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bots []BotListing
	for rows.Next() {
		var bot BotListing
		var token string
		var link avatarLink
		var room BotRoom
		if err := rows.Scan(&bot.ID, &bot.Name, &token, &link.secret, &link.version, &room.ID, &room.Name); err != nil {
			return nil, err
		}
		if len(bots) == 0 || bots[len(bots)-1].ID != bot.ID {
			bot.Avatar, err = link.path(bot.ID, bot.Name)
			if err != nil {
				return nil, err
			}
			bot.Key = BotCredential{UserID: bot.ID, Token: token}.Key()
			bots = append(bots, bot)
		}
		if room.ID != 0 {
			last := &bots[len(bots)-1]
			last.Rooms = append(last.Rooms, room)
		}
	}
	return bots, rows.Err()
}

func BotForEdit(ctx context.Context, db sqlite.DB, actor, id int64) (BotEdit, string, error) {
	var edit BotEdit
	var link avatarLink
	err := sqlite.ScanRow(ctx, db, `SELECT u.name,b.webhook_url,`+avatarFields+`
 FROM users u JOIN bot_credentials b ON b.user_id=u.id `+avatarJoins+`
 WHERE u.id=? AND u.status='active' AND u.role='bot'
 AND `+botAdministrator, []any{id, actor}, &edit.Name, &edit.WebhookURL, &link.secret, &link.version)
	if err != nil {
		return BotEdit{}, "", err
	}
	avatar, err := link.path(id, edit.Name)
	return edit, avatar, err
}
