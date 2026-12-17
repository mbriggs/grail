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
		// Bots cannot sign in. The authentication schema requires a unique address.
		input := Registration{Name: edit.Name, Avatar: edit.Avatar}
		bot, err := input.create(ctx, tx, rand.Text()+"@bots.invalid", "", "bot")
		if err != nil {
			return err
		}
		_, err = BotCredentials.Create(ctx, tx, BotCredentials.UserID.Set(bot.ID), BotCredentials.Token.Set(rand.Text()), BotCredentials.WebhookURL.Set(edit.WebhookURL))
		return err
	})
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
