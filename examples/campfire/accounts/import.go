package accounts

import (
	"context"
	"database/sql"
	"errors"

	"github.com/mbriggs/grail/examples/campfire/imports"
	"github.com/mbriggs/grail/record/sqlite"
)

func ImportPerson(ctx context.Context, tx *sqlite.Tx, source string, p imports.Person) (User, error) {
	address, err := NormalizeEmail(p.Email)
	if err != nil {
		return User{}, imports.ErrUnreadable
	}
	if p.Bot {
		if source == "slack" {
			bot, err := Users.Where(Users.Role.Eq("bot"), Users.Name.Eq(p.Name)).First(ctx, tx)
			if !errors.Is(err, sql.ErrNoRows) {
				return bot, err
			}
		}
		return (Registration{Name: p.Name}).createBot(ctx, tx, "")
	}
	if address != "" {
		user, err := Users.Where(Users.EmailAddress.Eq(address)).First(ctx, tx)
		if !errors.Is(err, sql.ErrNoRows) {
			return user, err
		}
	}
	if p.Deactivated {
		return Users.Create(ctx, tx, Users.Name.Set(p.Name), Users.EmailAddress.SetPtr(optionalEmail(address)), Users.PasswordDigest.Set(""), Users.Status.Set("deactivated"))
	}
	return (Registration{Name: p.Name}).create(ctx, tx, address, "", "member")
}
