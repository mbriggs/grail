package accounts

import (
	"context"
	"crypto/rand"
	"database/sql"

	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record/sqlite"
)

type verification struct{ Address, Code string }

type verificationDelivery struct {
	verification
	MessageID string
}

const verifications sqlitejob.Queue[verificationDelivery] = "users.verify"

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

// VerificationAddress identifies the same recipient for rate limits and delivery.
func VerificationAddress(raw string) (string, error) {
	address, err := NormalizeEmail(raw)
	if err != nil || !mailer.ValidAddress(address) {
		return "", ErrRegistration
	}
	return address, nil
}

func RequestVerification(ctx context.Context, db *sql.DB, code, raw string) error {
	address, err := VerificationAddress(raw)
	if err != nil {
		return err
	}
	return verifications.Submit(ctx, sqlite.Wrap(db), verificationDelivery{verification{address, code}, rand.Text()})
}
