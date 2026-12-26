package accounts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

type Registration struct {
	Name     string `db:"name"`
	Email    string `db:"email_address"`
	Password string `db:"password"`
	Avatar   []byte
}

var ErrRegistration = errors.New("provide a name, email address and nonblank password of at most 72 bytes")

func (input Registration) credentials() (string, string, error) {
	address, err := NormalizeEmail(input.Email)
	if err != nil || address == "" || strings.TrimSpace(input.Name) == "" {
		return "", "", ErrRegistration
	}
	digest, err := passwordDigest(input.Password)
	if errors.Is(err, ErrPassword) {
		return "", "", ErrRegistration
	}
	if err != nil {
		return "", "", err
	}
	return address, string(digest), nil
}

func (input Registration) create(ctx context.Context, tx record.Tx, address, digest, role string) (User, error) {
	user, err := Users.Create(ctx, tx, Users.Name.Set(input.Name), Users.EmailAddress.SetPtr(model.Optional(address)), Users.PasswordDigest.Set(digest), Users.Role.Set(role))
	if err != nil {
		return User{}, err
	}
	if input.Avatar != nil {
		if _, createErr := Avatars.Create(ctx, tx, Avatars.UserID.Set(user.ID), Avatars.Data.Set(input.Avatar)); createErr != nil {
			return User{}, createErr
		}
	}
	err = joinOpenRooms(ctx, tx, user.ID)
	return user, err
}

// SetUp returns an empty token if another visitor completed setup first.
func SetUp(ctx context.Context, db record.DB, input Registration) (string, error) {
	address, digest, err := input.credentials()
	if err != nil {
		return "", err
	}
	return record.Transaction(ctx, db, func(tx record.Tx) (string, error) {
		// Reserve the singleton before any other writes. A concurrent loser
		// must never start a session for the winning administrator.
		id, err := reserveAccount(ctx, tx)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		var secret [32]byte
		rand.Read(secret[:])
		if _, createErr := MentionKeys.Create(ctx, tx, MentionKeys.AccountID.Set(id), MentionKeys.Secret.Set(secret[:])); createErr != nil {
			return "", createErr
		}
		if _, createErr := Invitations.Create(ctx, tx, Invitations.AccountID.Set(id), Invitations.Code.Set(joinCode())); createErr != nil {
			return "", createErr
		}
		user, err := input.create(ctx, tx, address, digest, "administrator")
		if err != nil {
			return "", err
		}
		room, err := createLobby(ctx, tx, user.ID)
		if err != nil {
			return "", err
		}
		if err := joinLobby(ctx, tx, user.ID, room); err != nil {
			return "", err
		}
		return issueSession(ctx, tx, user, "")
	})
}
