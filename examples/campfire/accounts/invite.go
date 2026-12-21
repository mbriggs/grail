package accounts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"math/big"

	"github.com/mbriggs/grail/record/sqlite"
)

var ErrRegistered = errors.New("already registered")

func joinCode() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	code := []byte("0000-0000-0000")
	for i, c := range code {
		if c == '-' {
			continue
		}
		index, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(err)
		}
		code[i] = alphabet[index.Int64()]
	}
	return string(code)
}

func RotateInvite(ctx context.Context, db *sql.DB, user int64) error {
	return accountChange(changeInvitation(ctx, sqlite.Wrap(db), joinCode(), user))
}

// JoinPage reads the invitation, branding and verification policy in one
// snapshot. Join checks the invitation and policy again under the write lock.
func JoinPage(ctx context.Context, db *sql.DB, code string) (LoginPage, error) {
	row, err := joinPage(ctx, sqlite.Wrap(db), code)
	return LoginPage{Name: row.Name, VerifyEmailAddresses: row.VerifyEmailAddresses, Branding: Branding{LogoVersion: row.LogoVersion, StylesVersion: row.StylesVersion}}, err
}

func (m MailLinks) Join(ctx context.Context, db *sql.DB, code, token string, input Registration) (string, error) {
	address, digest, err := input.credentials()
	if err != nil {
		return "", err
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		// BEGIN IMMEDIATE serializes code rotation, duplicate signups and
		// creation of open rooms with these checks and membership grants.
		verify, err := invitationPolicy(ctx, tx, code)
		if err != nil {
			return "", err
		}
		if verify && m.Enabled() && m.Address(code, token) != address {
			return "", ErrRegistration
		}
		exists, err := Users.Where(Users.EmailAddress.Eq(address)).Exists(ctx, tx)
		if err != nil {
			return "", err
		}
		if exists {
			return "", ErrRegistered
		}
		user, err := input.create(ctx, tx, address, digest, "member")
		if err != nil {
			return "", err
		}
		return issueSession(ctx, tx, user, "")
	})
}
