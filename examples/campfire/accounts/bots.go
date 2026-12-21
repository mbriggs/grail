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

	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
)

// BotEdit preserves the current name when Name is nil. An empty WebhookURL
// clears the webhook.
type BotEdit struct {
	Name       *string `db:"name"`
	WebhookURL string  `db:"webhook_url"`
	Avatar     []byte
}

const ErrBot validationMessage = "Provide a name and an optional HTTP or HTTPS webhook URL."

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

func activeBots() record.Collection[User] {
	return Users.Where(Users.Role.Eq("bot"), Users.Status.Eq("active"))
}

func CreateBot(ctx context.Context, db record.DB, actor int64, edit BotEdit) error {
	return Administer(ctx, db, actor, func(tx record.Tx) error {
		if err := edit.prepare(); err != nil {
			return err
		}
		input := Registration{Name: *edit.Name, Avatar: edit.Avatar}
		_, err := input.createBot(ctx, tx, edit.WebhookURL)
		return err
	})
}

func (input Registration) createBot(ctx context.Context, tx record.Tx, webhookURL string) (User, error) {
	bot, err := input.create(ctx, tx, "", "", "bot")
	if err != nil {
		return User{}, err
	}
	_, err = BotCredentials.Create(ctx, tx, BotCredentials.UserID.Set(bot.ID), BotCredentials.Token.Set(rand.Text()), BotCredentials.WebhookURL.Set(webhookURL))
	return bot, err
}

func changeBot(ctx context.Context, db record.DB, actor, id int64, change func(record.Tx, User) error) error {
	return Administer(ctx, db, actor, func(tx record.Tx) error {
		bot, err := activeBots().Where(Users.ID.Eq(id)).First(ctx, tx)
		if err != nil {
			return err
		}
		return change(tx, *bot)
	})
}

func UpdateBot(ctx context.Context, db record.DB, actor, id int64, edit BotEdit) error {
	return changeBot(ctx, db, actor, id, func(tx record.Tx, bot User) error {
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

func ResetBotKey(ctx context.Context, db record.DB, actor, id int64) error {
	return changeBot(ctx, db, actor, id, func(tx record.Tx, _ User) error {
		_, err := BotCredentials.Update(ctx, tx, id, BotCredentials.Token.Set(rand.Text()))
		return err
	})
}

func DeactivateBot(ctx context.Context, store events.Store, actor, id int64) error {
	return changeBot(ctx, store.DB, actor, id, func(tx record.Tx, bot User) error {
		if _, err := BotCredentials.Where(BotCredentials.UserID.Eq(id)).DeleteAll(ctx, tx); err != nil {
			return err
		}
		return deactivate(ctx, store.In(tx), bot)
	})
}

func (c BotCredential) Key() string { return fmt.Sprintf("%d-%s", c.UserID, c.Token) }

func AuthenticateBot(ctx context.Context, db record.DB, key string) (int64, error) {
	raw, token, _ := strings.Cut(strings.TrimSpace(key), "-")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || token == "" {
		return 0, ErrUnauthorized
	}
	expected, err := activeBotToken(ctx, db, id)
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
	Name, Avatar, Key string
	Rooms             []BotRoom
	ID                int64
}

type BotRoom struct {
	Name string
	ID   int64
}

// BotDirectory reads keys and their non-direct destinations in the same
// snapshot as the administrator check. A bot can have no shared rooms.
func BotDirectory(ctx context.Context, db record.DB, actor int64) ([]BotListing, error) {
	var bots []BotListing
	err := botDirectory(ctx, db, actor, func(row botDirectoryRow) error {
		bot := BotListing{ID: row.ID, Name: row.Name}
		if len(bots) == 0 || bots[len(bots)-1].ID != bot.ID {
			link := NewAvatarLink(row.Secret, row.Version)
			var err error
			bot.Avatar, err = link.Path(bot.ID, bot.Name)
			if err != nil {
				return err
			}
			bot.Key = BotCredential{UserID: bot.ID, Token: row.Token}.Key()
			bots = append(bots, bot)
		}
		if row.RoomID != 0 {
			room := BotRoom{ID: row.RoomID, Name: row.RoomName}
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

func BotForEdit(ctx context.Context, db record.DB, actor, id int64) (BotDetails, error) {
	row, err := botForEdit(ctx, db, actor, id)
	edit := BotDetails{Name: row.Name, WebhookURL: row.WebhookURL}
	link := NewAvatarLink(row.Secret, row.Version)
	if err != nil {
		return BotDetails{}, err
	}
	edit.AvatarPath, err = link.Path(id, edit.Name)
	return edit, err
}
