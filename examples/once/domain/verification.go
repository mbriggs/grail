package domain

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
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

func RequestVerification(ctx context.Context, db *sql.DB, code, address string) error {
	if !mailer.ValidAddress(address) {
		return ErrRegistration
	}
	return verifications.Enqueue(ctx, db, verification{address, code})
}

func (m AccountMailer) VerificationPoll(db *sql.DB, invites InvitationsByMail) (job.Poll, error) {
	origin, err := m.origin()
	if err != nil {
		return nil, err
	}
	if !invites.Enabled() {
		return nil, errors.New("missing invitation key")
	}
	join, err := accountViews("email_verification")
	if err != nil {
		return nil, err
	}
	existing, err := accountViews("existing_account")
	if err != nil {
		return nil, err
	}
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
		page := accountMail{Account: account.Name}
		key := fmt.Sprintf("verify-%d", id)
		user, err := activePeople().Where(Users.EmailAddress.Eq(v.Address)).First(ctx, db)
		if err == nil {
			page.FirstName = firstName(user.Name)
			page.Link = origin + "/session/new?email_address=" + url.QueryEscape(v.Address)
			page.ResetLink = origin + "/session/password_resets/new"
			return m.send(ctx, existing, page, key, v.Address, "You already have an account on "+account.Name)
		}
		if !report.Single(err) || !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		token, err := invites.links.EncryptURL(v, time.Now().Add(24*time.Hour))
		if err != nil {
			return err
		}
		page.Link = origin + "/join/" + v.Code + "?verification_token=" + token
		return m.send(ctx, join, page, key, v.Address, "Finish joining "+account.Name)
	}), nil
}
