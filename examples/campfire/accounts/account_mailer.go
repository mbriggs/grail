package accounts

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"html/template"
	"time"

	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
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

type mailBrand struct {
	Name string
	Logo template.URL
}

type accountMail struct {
	FirstName, Button, Link, ResetLink, Lifetime string
}

func resetMail(name, origin, token string) accountMail {
	return accountMail{FirstName: FirstName(name), Button: "Choose a new password",
		Link: origin + paths.Reset(token), Lifetime: calendar.Decompose(resetLifetime).String()}
}

func existingMail(name, origin, address string) accountMail {
	return accountMail{FirstName: FirstName(name), Button: "Sign in",
		Link: origin + paths.SignInFor(address), ResetLink: origin + paths.NewReset}
}

func verificationMail(origin, code, token string) accountMail {
	return accountMail{Button: "Finish signing up", Link: origin + paths.VerifiedJoin(code, token),
		Lifetime: calendar.Decompose(verificationLifetime).String()}
}

// MailPreviews renders the delivery templates without a database, keys or transport.
func MailPreviews(icon []byte) (map[string]mailer.Message, error) {
	const origin = "https://campfire.example"
	logo := mailer.Inline("logo.png", "image/png", icon)
	src, err := logo.URL()
	if err != nil {
		return nil, err
	}
	brand := mailBrand{Name: "Campfire", Logo: src}
	messages := make(map[string]mailer.Message)
	for action, page := range map[string]accountMail{
		"reset":              resetMail("Ada", origin, "preview"),
		"existing_account":   existingMail("Ada", origin, "ada@example.org"),
		"email_verification": verificationMail(origin, "demo", "preview"),
	} {
		views, err := accountViews(action)
		if err != nil {
			return nil, err
		}
		messages[action], err = views.Render(brand, page, mailer.Message{Attachments: []mailer.Attachment{logo}})
		if err != nil {
			return nil, err
		}
	}
	return messages, nil
}

func accountViews(action string) (*mailer.Views[mailBrand, accountMail], error) {
	return mailer.LoadViews[mailBrand, accountMail](accountMailFiles, "account_mailer/"+action)
}

func (m AccountMailer) Poll(db *sql.DB, links MailLinks) (job.Poll, error) {
	if m.Deliver == nil {
		return nil, errors.New("missing account mail delivery")
	}
	sender, err := mailer.ParseSender(m.From)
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
	send := func(ctx context.Context, views *mailer.Views[mailBrand, accountMail], account LoginPage, page accountMail, id, to, subject string) error {
		// The origin passed HTTPSOrigin above. SmallLogoPath escapes its version.
		brand := mailBrand{Name: account.Name, Logo: template.URL(origin + account.SmallLogoPath())}
		message, err := views.Render(brand, page, sender.Message(id, to, subject))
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
		page := resetMail(user.Name, origin, token)
		return send(ctx, resetViews, brand, page, delivery.MessageID, user.Email(), "Reset your password")
	}
	verify := func(ctx context.Context, _ int64, v verificationDelivery) error {
		// Check the invitation, policy and membership in one snapshot on each attempt.
		var account LoginPage
		var member *string
		err := db.QueryRowContext(ctx, `SELECT a.name,`+logoVersion+`,
 (SELECT name FROM users WHERE email_address=? AND status='active' AND role<>'bot')`+
			invitedAccount+" AND a.verify_email_addresses", v.Address, v.Code).Scan(&account.Name, &account.LogoVersion, &member)
		if report.IsOnly(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}

		if member != nil {
			page := existingMail(*member, origin, v.Address)
			return send(ctx, existing, account, page, v.MessageID, v.Address, "You already have an account on "+account.Name)
		}
		token, err := links.invitations.EncryptURL(v.verification, time.Now().Add(verificationLifetime))
		if err != nil {
			return err
		}
		page := verificationMail(origin, v.Code, token)
		return send(ctx, join, account, page, v.MessageID, v.Address, "Finish joining "+account.Name)
	}
	return sqlitejob.Select(db, nil,
		sqlitejob.Runner[resetDelivery]{Queue: resets}.Handle(reset),
		sqlitejob.Runner[verificationDelivery]{Queue: verifications}.Handle(verify),
	)
}
