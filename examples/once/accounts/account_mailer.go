package accounts

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
)

//go:embed account_mailer/*.grail
var accountMailFiles embed.FS

type AccountMailer struct {
	Origin  string
	From    mail.Address
	Deliver func(context.Context, mailer.Message) error
}

func (m AccountMailer) origin() (string, error) {
	if m.Deliver == nil || !mailer.ValidAddress(m.From.Address) {
		return "", errors.New("invalid account mailer configuration")
	}
	return mailer.HTTPSOrigin(m.Origin)
}

type accountMail struct {
	FirstName, Account, Link, ResetLink string
}

func accountViews(action string) (*mailer.Views[struct{}, accountMail], error) {
	return mailer.LoadViews[struct{}, accountMail](accountMailFiles, "account_mailer/"+action)
}

func (m AccountMailer) send(ctx context.Context, views *mailer.Views[struct{}, accountMail], page accountMail, id, to, subject string) error {
	_, host, _ := strings.Cut(m.From.Address, "@")
	message, err := views.Render(struct{}{}, page, mailer.Message{
		ID: id + "@" + host, From: m.From, To: []mail.Address{{Address: to}}, Subject: subject,
	})
	if err != nil {
		return err
	}
	return m.Deliver(ctx, message)
}

func (m AccountMailer) Poll(db *sql.DB, links MailLinks) (job.Poll, error) {
	origin, err := m.origin()
	if err != nil {
		return nil, err
	}
	if !links.Enabled() {
		return nil, errors.New("missing account mail key")
	}
	views, err := accountViews("reset")
	if err != nil {
		return nil, err
	}
	join, err := accountViews("email_verification")
	if err != nil {
		return nil, err
	}
	existing, err := accountViews("existing_account")
	if err != nil {
		return nil, err
	}
	reset := func(ctx context.Context, id int64, req resetRequest) error {
		user, err := req.owner(ctx, db)
		if report.Single(err) && errors.Is(err, signed.ErrInvalid) {
			return nil
		}
		if err != nil {
			return err
		}
		token, err := links.resets.EncryptURL(req, time.Now().Add(resetLifetime))
		if err != nil {
			return err
		}
		page := accountMail{FirstName: FirstName(user.Name), Link: origin + "/session/password_resets/" + token}
		return m.send(ctx, views, page, fmt.Sprintf("reset-%d", id), user.Email(), "Reset your password")
	}
	verify := func(ctx context.Context, id int64, v verification) error {
		// Check the invitation, policy and membership in one snapshot on each attempt.
		var page accountMail
		var member *string
		err := db.QueryRowContext(ctx, `SELECT a.name,
 (SELECT name FROM users WHERE email_address=? AND status='active' AND role<>'bot')`+
			invitedAccount+" AND a.verify_email_addresses", v.Address, v.Code).Scan(&page.Account, &member)
		if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		key := fmt.Sprintf("verify-%d", id)
		if member != nil {
			page.FirstName = FirstName(*member)
			page.Link = origin + "/session/new?email_address=" + url.QueryEscape(v.Address)
			page.ResetLink = origin + "/session/password_resets/new"
			return m.send(ctx, existing, page, key, v.Address, "You already have an account on "+page.Account)
		}
		token, err := links.invitations.EncryptURL(v, time.Now().Add(24*time.Hour))
		if err != nil {
			return err
		}
		page.Link = origin + "/join/" + v.Code + "?verification_token=" + token
		return m.send(ctx, join, page, key, v.Address, "Finish joining "+page.Account)
	}
	return sqlitejob.Select(db, nil,
		sqlitejob.Runner[resetRequest]{Queue: resets}.Handle(reset),
		sqlitejob.Runner[verification]{Queue: verifications}.Handle(verify),
	)
}
