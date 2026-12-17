package domain

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"

	"github.com/mbriggs/grail/record/sqlite"
	"golang.org/x/crypto/bcrypt"
)

type Registration struct {
	Name     string `db:"name"`
	Email    string `db:"email_address"`
	Password string `db:"password"`
	Avatar   []byte
}

var ErrRegistration = errors.New("provide a name, email address and password of at most 72 bytes")

func (input Registration) credentials() (string, string, error) {
	address, err := NormalizeEmail(input.Email)
	if err != nil || address == "" || strings.TrimSpace(input.Name) == "" || len(input.Password) == 0 || len(input.Password) > 72 {
		return "", "", ErrRegistration
	}
	digest, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	if err != nil {
		return "", "", err
	}
	return address, string(digest), nil
}

func (input Registration) create(ctx context.Context, tx *sqlite.Tx, address, digest, role string) (User, error) {
	user, err := Users.Create(ctx, tx, Users.Name.Set(input.Name), Users.EmailAddress.SetPtr(optionalEmail(address)), Users.PasswordDigest.Set(digest), Users.Role.Set(role))
	if err != nil {
		return User{}, err
	}
	if input.Avatar != nil {
		if _, err := Avatars.Create(ctx, tx, Avatars.UserID.Set(user.ID), Avatars.Data.Set(input.Avatar)); err != nil {
			return User{}, err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memberships(room_id,user_id)
 SELECT id,? FROM rooms WHERE type='Rooms::Open'`, user.ID)
	return user, err
}

// SetUp returns an empty token if another visitor completed setup first.
func SetUp(ctx context.Context, db *sql.DB, input Registration) (string, error) {
	address, digest, err := input.credentials()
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
		var secret [32]byte
		rand.Read(secret[:])
		if _, err := MentionKeys.Create(ctx, tx, MentionKeys.AccountID.Set(id), MentionKeys.Secret.Set(secret[:])); err != nil {
			return "", err
		}
		if _, err := Invitations.Create(ctx, tx, Invitations.AccountID.Set(id), Invitations.Code.Set(joinCode())); err != nil {
			return "", err
		}
		user, err := input.create(ctx, tx, address, digest, "administrator")
		if err != nil {
			return "", err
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
