package domain

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
)

type verification struct{ Address, Code string }

const verifications sqlitejob.Queue[verification] = "users.verify"

type InvitationsByMail struct {
	links *signed.Encryptor[verification]
}

func NewInvitationsByMail(secret string) (InvitationsByMail, error) {
	if secret == "" {
		return InvitationsByMail{}, nil
	}
	key, err := hex.DecodeString(secret)
	if err != nil {
		return InvitationsByMail{}, signed.ErrEncryptionKey
	}
	links, err := signed.NewEncryptor[verification]("join-email", key)
	return InvitationsByMail{links}, err
}

func (m InvitationsByMail) Enabled() bool { return m.links != nil }

func (m InvitationsByMail) Address(code, token string) string {
	if !m.Enabled() {
		return ""
	}
	v, err := m.links.Decrypt(token)
	if err != nil || v.Code != code {
		return ""
	}
	return v.Address
}

func UpdateSettings(ctx context.Context, db *sql.DB, user int64, verification, restricted *bool) (bool, error) {
	result, err := db.ExecContext(ctx, `UPDATE accounts SET verify_email_addresses=coalesce(?,verify_email_addresses), restrict_room_creation=coalesce(?,restrict_room_creation) WHERE id=1
 AND EXISTS(SELECT 1 FROM users WHERE id=? AND role='administrator' AND status='active')`, verification, restricted, user)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func RequestVerification(ctx context.Context, db *sql.DB, code, address string) error {
	if !mailer.ValidAddress(address) {
		return ErrRegistration
	}
	return verifications.Enqueue(ctx, db, verification{address, code})
}

func (m PasswordMailer) VerificationPoll(db *sql.DB, invites InvitationsByMail) (job.Poll, error) {
	origin, err := m.origin()
	if err != nil {
		return nil, err
	}
	if !invites.Enabled() {
		return nil, errors.New("missing invitation key")
	}
	_, host, _ := strings.Cut(m.From, "@")
	return verifications.Poll(db, func(ctx context.Context, id int64, v verification) error {
		// A rotated invitation must not result in fresh mail for a stale link.
		account, err := Accounts.Find(ctx, db, 1)
		if err != nil || !account.VerifyEmailAddresses {
			return err
		}
		_, err = Invitations.Where(Invitations.Code.Eq(v.Code)).First(ctx, db)
		if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		exists, err := activePeople().Where(Users.EmailAddress.Eq(v.Address)).Exists(ctx, db)
		if err != nil {
			return err
		}
		msg := mailer.Message{ID: fmt.Sprintf("verify-%d@%s", id, host), From: mail.Address{Address: m.From}, To: []mail.Address{{Address: v.Address}}}
		if exists {
			msg.Subject = "You already have an account on " + account.Name
			msg.Body = "Sign in to your existing account.\n\n" + origin + "/session/new"
		} else {
			token, err := invites.links.EncryptURL(v, time.Now().Add(24*time.Hour))
			if err != nil {
				return err
			}
			msg.Subject = "Finish joining " + account.Name
			msg.Body = "Finish signing up within one day.\n\n" + origin + "/join/" + v.Code + "?verification_token=" + token
		}
		return m.Deliver(ctx, msg)
	}), nil
}
