package accounts

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
)

//go:embed account_mailer/*.grail
var accountMailFiles embed.FS

type AccountMailer struct {
	Passwords Passwords
	Origin    string
	From      mail.Address
	Deliver   func(context.Context, mailer.Message) error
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

func (m AccountMailer) ResetPoll(db *sql.DB) (job.Poll, error) {
	origin, err := m.origin()
	if err != nil {
		return nil, err
	}
	if m.Passwords.links == nil {
		return nil, errors.New("missing password key")
	}
	views, err := accountViews("reset")
	if err != nil {
		return nil, err
	}
	send := func(ctx context.Context, id int64, req resetRequest) error {
		user, err := req.owner(ctx, db)
		if report.Single(err) && errors.Is(err, signed.ErrInvalid) {
			return nil
		}
		if err != nil {
			return err
		}
		token, err := m.Passwords.links.EncryptURL(req, time.Now().Add(m.Passwords.lifetime))
		if err != nil {
			return err
		}
		page := accountMail{FirstName: FirstName(user.Name), Link: origin + "/session/password_resets/" + token}
		return m.send(ctx, views, page, fmt.Sprintf("reset-%d", id), user.Email(), "Reset your password")
	}
	return resets.Poll(db, send), nil
}
