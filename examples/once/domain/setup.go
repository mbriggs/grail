package domain

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/mbriggs/grail/record/sqlite"
	"golang.org/x/crypto/bcrypt"
)

type Registration struct {
	Name, Email, Password string
	Avatar                []byte
}

var ErrRegistration = errors.New("provide a name, email address and password of at most 72 bytes")

// SetUp returns an empty token if another visitor completed setup first.
func SetUp(ctx context.Context, db *sql.DB, input Registration) (string, error) {
	address, err := NormalizeEmail(input.Email)
	if err != nil || address == "" || strings.TrimSpace(input.Name) == "" || len(input.Password) == 0 || len(input.Password) > 72 {
		return "", ErrRegistration
	}
	digest, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		// Reserve the singleton before any other writes. A concurrent loser
		// must never start a session for the winning administrator.
		var id int64
		err := tx.QueryRowContext(ctx, "INSERT INTO accounts(id,name) VALUES(1,'Campfire') ON CONFLICT(id) DO NOTHING RETURNING id").Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		user, err := Users.Create(ctx, tx, Users.Name.Set(input.Name), Users.EmailAddress.Set(address), Users.PasswordDigest.Set(string(digest)), Users.Role.Set("administrator"))
		if err != nil {
			return "", err
		}
		if input.Avatar != nil {
			if _, err := Avatars.Create(ctx, tx, Avatars.UserID.Set(user.ID), Avatars.Data.Set(input.Avatar)); err != nil {
				return "", err
			}
		}
		room, err := Rooms.Create(ctx, tx, Rooms.Name.Set("All Talk"), Rooms.Type.Set("Rooms::Open"), Rooms.CreatorID.Set(user.ID))
		if err != nil {
			return "", err
		}
		if _, err := Memberships.Create(ctx, tx, Memberships.UserID.Set(user.ID), Memberships.RoomID.Set(room.ID)); err != nil {
			return "", err
		}
		return issueSession(ctx, tx, user, "")
	})
}
