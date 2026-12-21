package accounts

import (
	"context"
	"database/sql"
	"errors"

	"github.com/mbriggs/grail/examples/campfire/imports"
	"github.com/mbriggs/grail/record"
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
			if err == nil {
				return *bot, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return User{}, err
			}
		}
		return (Registration{Name: p.Name}).createBot(ctx, tx, "")
	}
	if address != "" {
		user, err := Users.Where(Users.EmailAddress.Eq(address)).First(ctx, tx)
		if err == nil {
			return *user, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return User{}, err
		}
	}
	if p.Deactivated {
		return Users.Create(ctx, tx, Users.Name.Set(p.Name), Users.EmailAddress.SetPtr(optionalEmail(address)), Users.PasswordDigest.Set(""), Users.Status.Set("deactivated"))
	}
	return (Registration{Name: p.Name}).create(ctx, tx, address, "", "member")
}

// PendingAvatar remembers which local account matched an exported person
// when the download began.
type PendingAvatar struct {
	SourceID string
	key      string
	userID   int64
}

// PendingAvatars checks only people with pictures in this export.
func PendingAvatars(ctx context.Context, db record.DB, prefix string, ids []string) ([]PendingAvatar, error) {
	// Start with the export and look up each origin by primary key.
	photos := []PendingAvatar{}
	err := pendingAvatars(ctx, db, ids, prefix, func(row pendingAvatarsRow) error {
		photos = append(photos, PendingAvatar{SourceID: row.SourceID, key: row.Key, userID: row.UserID})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return photos, nil
}

// Attach rechecks the origin and account in the same statement as the write.
// A profile edit, account claim or remapped identity during the download wins.
func (p PendingAvatar) Attach(ctx context.Context, tx *sqlite.Tx, image []byte) error {
	if image == nil {
		return nil
	}
	return attachAvatar(ctx, tx, image, p.key, p.userID)
}
