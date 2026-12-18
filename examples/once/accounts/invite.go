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
	return accountChange(db.ExecContext(ctx, `UPDATE invitations SET code=? WHERE account_id=1
 AND EXISTS(SELECT 1 FROM users WHERE id=? AND status='active' AND role='administrator')`, joinCode(), user))
}

const invitedAccount = " FROM accounts a JOIN invitations i ON i.account_id=a.id WHERE a.id=1 AND i.code=?"

// JoinPage reads the invitation, branding and verification policy in one
// snapshot. Join checks the invitation and policy again under the write lock.
func JoinPage(ctx context.Context, db *sql.DB, code string) (LoginPage, error) {
	var page LoginPage
	err := db.QueryRowContext(ctx, `SELECT a.name,a.verify_email_addresses,`+LogoVersionSQL+","+stylesVersion+invitedAccount, code).
		Scan(&page.Name, &page.VerifyEmailAddresses, &page.LogoVersion, &page.StylesVersion)
	return page, err
}

func (m InvitationsByMail) Join(ctx context.Context, db *sql.DB, code, token string, input Registration) (string, error) {
	address, digest, err := input.credentials()
	if err != nil {
		return "", err
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		// BEGIN IMMEDIATE serializes code rotation, duplicate signups and
		// creation of open rooms with these checks and membership grants.
		var verify bool
		if err := tx.QueryRowContext(ctx, "SELECT a.verify_email_addresses"+invitedAccount, code).Scan(&verify); err != nil {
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
