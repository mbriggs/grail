package domain

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"

	"github.com/mbriggs/grail/examples/once/imports"
	"github.com/mbriggs/grail/record/sqlite"
)

// Use the source identity on retries, even after a local rename or
// change of address. Only Slack supplies an address for account matching.
func (h history) person(ctx context.Context, tx *sqlite.Tx, p imports.Person) (int64, error) {
	if p.ID == "" && !p.Bot {
		return h.creator, nil
	}
	key := h.plan.Source + "/user/" + p.ID
	if p.ID == "" {
		key = "slack/bot/" + p.Name
	}
	origin, err := ImportOrigins.Find(ctx, tx, key)
	if err == nil {
		return *origin.UserID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	user, err := h.account(ctx, tx, p)
	if err != nil {
		return 0, err
	}
	_, err = ImportOrigins.Create(ctx, tx, ImportOrigins.KeyColumn.Set(key), ImportOrigins.UserID.Set(user.ID))
	return user.ID, err
}

func (h history) account(ctx context.Context, tx *sqlite.Tx, p imports.Person) (User, error) {
	address, err := NormalizeEmail(p.Email)
	if err != nil {
		return User{}, imports.ErrUnreadable
	}
	if p.Bot {
		if h.plan.Source == "slack" {
			bot, err := Users.Where(Users.Role.Eq("bot"), Users.Name.Eq(p.Name)).First(ctx, tx)
			if !errors.Is(err, sql.ErrNoRows) {
				return bot, err
			}
		}
		return createBot(ctx, tx, BotEdit{Name: p.Name})
	}
	if address != "" {
		user, err := Users.Where(Users.EmailAddress.Eq(address)).First(ctx, tx)
		if !errors.Is(err, sql.ErrNoRows) {
			return user, err
		}
	} else {
		address = rand.Text() + "@imports.invalid"
	}
	if p.Deactivated {
		return Users.Create(ctx, tx, Users.Name.Set(p.Name), Users.EmailAddress.Set(address), Users.PasswordDigest.Set(""), Users.Status.Set("deactivated"))
	}
	return (Registration{Name: p.Name}).create(ctx, tx, address, "", "member")
}
