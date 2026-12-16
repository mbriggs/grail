package domain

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
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
)

//go:embed password_mailer/*.grail
var passwordFiles embed.FS

type PasswordMailer struct {
	Passwords    Passwords
	Origin, From string
	Deliver      func(context.Context, mailer.Message) error
}

func (m PasswordMailer) origin() (string, error) {
	base, err := url.Parse(m.Origin)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RequestURI() != "/" || base.Fragment != "" {
		return "", errors.New("set an HTTPS origin for password links")
	}
	if m.Deliver == nil || !mailer.ValidAddress(m.From) {
		return "", errors.New("invalid password mailer configuration")
	}
	return "https://" + base.Host, nil
}

func (m PasswordMailer) Poll(db *sql.DB) (job.Poll, error) {
	origin, err := m.origin()
	if err != nil {
		return nil, err
	}
	if m.Passwords.links == nil {
		return nil, errors.New("missing password key")
	}
	views, err := mailer.LoadViews[struct{}, string](passwordFiles, "password_mailer/reset")
	if err != nil {
		return nil, err
	}
	_, host, _ := strings.Cut(m.From, "@")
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
		link := origin + "/session/password_resets/" + token
		message, err := views.Render(struct{}{}, link, mailer.Message{
			ID: fmt.Sprintf("reset-%d@%s", id, host), From: mail.Address{Address: m.From}, To: []mail.Address{{Address: user.EmailAddress}}, Subject: "Reset your password",
		})
		if err != nil {
			return err
		}
		return m.Deliver(ctx, message)
	}
	return resets.Poll(db, send), nil
}
