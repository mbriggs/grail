package accounts

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"net/mail"
	"net/url"
	"time"

	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
)

//go:embed account_mailer/*.grail layouts/mailer.html.grail
var accountMailFiles embed.FS

type AccountMailer struct {
	Origin  string
	From    string
	Deliver func(context.Context, mailer.Message) error
}

type mailBrand struct{ Name, Logo string }

type accountMail struct {
	Account, LogoVersion                         string
	FirstName, Button, Link, ResetLink, Lifetime string
}

func accountViews(action string) (*mailer.Views[mailBrand, accountMail], error) {
	return mailer.LoadViews[mailBrand, accountMail](accountMailFiles, "account_mailer/"+action)
}

func (m AccountMailer) Poll(db *sql.DB, links MailLinks) (job.Poll, error) {
	if m.Deliver == nil {
		return nil, errors.New("missing account mail delivery")
	}
	from, host, err := mailer.ParseSender(m.From)
	if err != nil {
		return nil, err
	}
	origin, err := mailer.HTTPSOrigin(m.Origin)
	if err != nil {
		return nil, err
	}
	if !links.Enabled() {
		return nil, errors.New("missing account mail key")
	}
	resetViews, resetErr := accountViews("reset")
	join, joinErr := accountViews("email_verification")
	existing, existingErr := accountViews("existing_account")
	if err := errors.Join(resetErr, joinErr, existingErr); err != nil {
		return nil, err
	}
	send := func(ctx context.Context, views *mailer.Views[mailBrand, accountMail], page accountMail, id, to, subject string) error {
		brand := mailBrand{Name: page.Account, Logo: origin + "/account/logo?size=small&v=" + url.QueryEscape(page.LogoVersion)}
		message, err := views.Render(brand, page, mailer.Message{
			ID: id + "@" + host, From: from, To: []mail.Address{{Address: to}}, Subject: subject,
		})
		if err != nil {
			return err
		}
		return m.Deliver(ctx, message)
	}

	reset := func(ctx context.Context, _ int64, delivery resetDelivery) error {
		user, err := delivery.owner(ctx, db)
		if report.IsOnly(err, signed.ErrInvalid) {
			return nil
		}
		if err != nil {
			return err
		}
		token, err := links.resets.EncryptURL(delivery.resetRequest, time.Now().Add(resetLifetime))
		if err != nil {
			return err
		}
		brand, err := SignInPage(ctx, db)
		if err != nil {
			return err
		}
		page := accountMail{
			Account: brand.Name, LogoVersion: brand.LogoVersion,
			Button:    "Choose a new password",
			FirstName: FirstName(user.Name),
			Link:      origin + "/session/password_resets/" + token,
			Lifetime:  calendar.Decompose(resetLifetime).String(),
		}
		return send(ctx, resetViews, page, delivery.MessageID, user.Email(), "Reset your password")
	}
	verify := func(ctx context.Context, _ int64, v verificationDelivery) error {
		// Check the invitation, policy and membership in one snapshot on each attempt.
		var page accountMail
		var member *string
		err := db.QueryRowContext(ctx, `SELECT a.name,`+LogoVersionSQL+`,
 (SELECT name FROM users WHERE email_address=? AND status='active' AND role<>'bot')`+
			invitedAccount+" AND a.verify_email_addresses", v.Address, v.Code).Scan(&page.Account, &page.LogoVersion, &member)
		if report.IsOnly(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}

		if member != nil {
			page.Button = "Sign in"
			page.FirstName = FirstName(*member)
			page.Link = origin + "/session/new?email_address=" + url.QueryEscape(v.Address)
			page.ResetLink = origin + "/session/password_resets/new"
			return send(ctx, existing, page, v.MessageID, v.Address, "You already have an account on "+page.Account)
		}
		token, err := links.invitations.EncryptURL(v.verification, time.Now().Add(verificationLifetime))
		if err != nil {
			return err
		}
		page.Button = "Finish signing up"
		page.Lifetime = calendar.Decompose(verificationLifetime).String()
		page.Link = origin + "/join/" + v.Code + "?verification_token=" + token
		return send(ctx, join, page, v.MessageID, v.Address, "Finish joining "+page.Account)
	}
	return sqlitejob.Select(db, nil,
		sqlitejob.Runner[resetDelivery]{Queue: resets}.Handle(reset),
		sqlitejob.Runner[verificationDelivery]{Queue: verifications}.Handle(verify),
	)
}
