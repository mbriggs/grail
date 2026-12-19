package accounts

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

// A nil name preserves the current name on update. A missing webhook clears it.
type BotEdit struct {
	Name       *string `db:"name"`
	WebhookURL string  `db:"webhook_url"`
	Avatar     []byte
}

var ErrBot = errors.New("Provide a name and an optional HTTP or HTTPS webhook URL.")

func (edit *BotEdit) prepare() error {
	if edit.Name == nil || strings.TrimSpace(*edit.Name) == "" {
		return ErrBot
	}
	// User::Bot removes a webhook when the submitted URL is blank.
	if strings.TrimSpace(edit.WebhookURL) == "" {
		edit.WebhookURL = ""
		return nil
	}
	u, err := url.Parse(edit.WebhookURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ErrBot
	}
	return nil
}

func activeBots() sqlite.Relation[User] {
	return Users.Where(Users.Role.Eq("bot"), Users.Status.Eq("active"))
}

func CreateBot(ctx context.Context, db *sql.DB, actor int64, edit BotEdit) error {
	return Administer(ctx, db, actor, func(tx *sqlite.Tx) error {
		if err := edit.prepare(); err != nil {
			return err
		}
		input := Registration{Name: *edit.Name, Avatar: edit.Avatar}
		_, err := input.createBot(ctx, tx, edit.WebhookURL)
		return err
	})
}

func (input Registration) createBot(ctx context.Context, tx *sqlite.Tx, webhookURL string) (User, error) {
	bot, err := input.create(ctx, tx, "", "", "bot")
	if err != nil {
		return User{}, err
	}
	_, err = BotCredentials.Create(ctx, tx, BotCredentials.UserID.Set(bot.ID), BotCredentials.Token.Set(rand.Text()), BotCredentials.WebhookURL.Set(webhookURL))
	return bot, err
}

func changeBot(ctx context.Context, db *sql.DB, actor, id int64, change func(*sqlite.Tx, User) error) error {
	return Administer(ctx, db, actor, func(tx *sqlite.Tx) error {
		bot, err := activeBots().Where(Users.ID.Eq(id)).First(ctx, tx)
		if err != nil {
			return err
		}
		return change(tx, bot)
	})
}

func UpdateBot(ctx context.Context, db *sql.DB, actor, id int64, edit BotEdit) error {
	return changeBot(ctx, db, actor, id, func(tx *sqlite.Tx, bot User) error {
		if edit.Name == nil {
			edit.Name = &bot.Name
		}
		if err := edit.prepare(); err != nil {
			return err
		}
		bot.Name = *edit.Name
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

const botDirectorySQL = `SELECT u.id,u.name,b.token,` + AvatarFields + `,coalesce(r.id,0),coalesce(r.name,'')
 FROM users u JOIN bot_credentials b ON b.user_id=u.id ` + AvatarJoins + `
 LEFT JOIN memberships m ON m.user_id=u.id LEFT JOIN shared_rooms r ON r.id=m.room_id
 WHERE u.status='active' AND u.role='bot'
 AND ` + botAdministrator + `
 ORDER BY lower(u.name),u.id,lower(r.name),r.id`

// BotDirectory reads keys and their non-direct destinations in the same
// snapshot as the administrator check. A bot can have no shared rooms.
func BotDirectory(ctx context.Context, db *sql.DB, actor int64) ([]BotListing, error) {
	var bots []BotListing
	var bot BotListing
	var token string
	var link AvatarLink
	var room BotRoom
	dest := []any{&bot.ID, &bot.Name, &token, &link.Secret, &link.Version, &room.ID, &room.Name}
	err := sqlite.ForEach(ctx, db, botDirectorySQL, []any{actor}, dest, func() error {
		if len(bots) == 0 || bots[len(bots)-1].ID != bot.ID {
			var err error
			bot.Avatar, err = link.Path(bot.ID, bot.Name)
			if err != nil {
				return err
			}
			bot.Key = BotCredential{UserID: bot.ID, Token: token}.Key()
			bots = append(bots, bot)
		}
		if room.ID != 0 {
			last := &bots[len(bots)-1]
			last.Rooms = append(last.Rooms, room)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return bots, nil
}

type BotDetails struct {
	Name, WebhookURL, AvatarPath string
}

func BotForEdit(ctx context.Context, db sqlite.DB, actor, id int64) (BotDetails, error) {
	var edit BotDetails
	var link AvatarLink
	err := sqlite.ScanRow(ctx, db, `SELECT u.name,b.webhook_url,`+AvatarFields+`
 FROM users u JOIN bot_credentials b ON b.user_id=u.id `+AvatarJoins+`
 WHERE u.id=? AND u.status='active' AND u.role='bot'
 AND `+botAdministrator, []any{id, actor}, &edit.Name, &edit.WebhookURL, &link.Secret, &link.Version)
	if err != nil {
		return BotDetails{}, err
	}
	edit.AvatarPath, err = link.Path(id, edit.Name)
	return edit, err
}
