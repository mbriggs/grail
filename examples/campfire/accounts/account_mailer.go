package accounts

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"time"

	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/preview"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

//go:embed account_mailer/*.grail layouts/mailer.html.grail
var accountMailFiles embed.FS

type AccountMailer struct {
	Deliver func(context.Context, mailer.Message) error
	Origin  string
	From    string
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

// MailPreviews loads synthetic examples without a database, keys or transport.
// Supply the accounts directory to pick up template edits on each request.
func MailPreviews(files fs.FS, icon []byte) (preview.Catalog, error) {
	const origin = "https://campfire.example"
	logo := mailer.Inline("logo.png", "image/png", icon)
	src, err := logo.URL()
	if err != nil {
		return nil, err
	}
	brand := mailBrand{Name: "Campfire", Logo: src}
	sender, err := mailer.ParseSender("Campfire <notifications@campfire.example>")
	if err != nil {
		return nil, err
	}
	examples := make(preview.Catalog)
	for action, sample := range map[string]struct {
		subject string
		page    accountMail
	}{
		"reset":              {"Reset your password", resetMail("Ada", origin, "preview")},
		"existing_account":   {"You already have an account on " + brand.Name, existingMail("Ada", origin, "ada@example.org")},
		"email_verification": {"Finish joining " + brand.Name, verificationMail(origin, "demo", "preview")},
	} {
		examples[action] = func() (mailer.Message, error) {
			views, err := accountViews(files, action)
			if err != nil {
				return mailer.Message{}, err
			}
			msg := sender.Message("preview-"+action, "ada@example.org", sample.subject)
			msg.Attachments = []mailer.Attachment{logo}
			return views.Render(brand, sample.page, msg)
		}
	}
	return examples, nil
}

func accountViews(files fs.FS, action string) (*mailer.Views[mailBrand, accountMail], error) {
	return mailer.LoadViews[mailBrand, accountMail](files, "account_mailer/"+action)
}

func (m AccountMailer) Poll(db record.DB, links MailLinks) (job.Poll, error) {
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
	resetViews, resetErr := accountViews(accountMailFiles, "reset")
	join, joinErr := accountViews(accountMailFiles, "email_verification")
	existing, existingErr := accountViews(accountMailFiles, "existing_account")
	if err := errors.Join(resetErr, joinErr, existingErr); err != nil {
		return nil, err
	}
	send := func(ctx context.Context, views *mailer.Views[mailBrand, accountMail], account LoginPage, page accountMail, id, to, subject string) error {
		// #nosec G203 -- HTTPSOrigin validates the origin and SmallLogoPath escapes its version.
		brand := mailBrand{Name: account.Name, Logo: template.URL(origin + account.SmallLogoPath())}
		message, err := views.Render(brand, page, sender.Message(id, to, subject))
		if err != nil {
			return err
		}
		// One attempt for each message. If its outcome is unclear, the job fails and doesn't send again.
		return job.Once(ctx, db, "account-mail:"+id, func(ctx context.Context) error { return m.Deliver(ctx, message) })
	}

	reset := func(ctx context.Context, _ int64, delivery resetDelivery) error {
		user, err := activePeople().Where(Users.EmailAddress.Eq(delivery.Address)).First(ctx, db)
		if report.IsOnly(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		token, err := links.resets.EncryptURL(resetFor(*user), time.Now().Add(resetLifetime))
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
		row, err := verificationAccount(ctx, db, v.Address, v.Code)
		if report.IsOnly(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}

		account := LoginPage{Name: row.Name, Branding: Branding{LogoVersion: row.LogoVersion}}
		if row.Member != nil {
			page := existingMail(*row.Member, origin, v.Address)
			return send(ctx, existing, account, page, v.MessageID, v.Address, "You already have an account on "+account.Name)
		}
		token, err := links.invitations.EncryptURL(v.verification, time.Now().Add(verificationLifetime))
		if err != nil {
			return err
		}
		page := verificationMail(origin, v.Code, token)
		return send(ctx, join, account, page, v.MessageID, v.Address, "Finish joining "+account.Name)
	}
	return job.Select(db, nil,
		resets.Handle(reset),
		verifications.Handle(verify),
	)
}
