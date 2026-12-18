package accounts

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailer"
)

type verification struct{ Address, Code string }

const verifications sqlitejob.Queue[verification] = "users.verify"

func (m MailLinks) Address(code, token string) string {
	if !m.Enabled() {
		return ""
	}
	v, err := m.invitations.Decrypt(token)
	if err != nil || v.Code != code {
		return ""
	}
	return v.Address
}

func RequestVerification(ctx context.Context, db *sql.DB, code, address string) error {
	if !mailer.ValidAddress(address) {
		return ErrRegistration
	}
	return verifications.Enqueue(ctx, db, verification{address, code})
}
