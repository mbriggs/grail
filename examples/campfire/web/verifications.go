package web

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/web"
)

type EmailVerifications struct{ Invited }

func (c EmailVerifications) actions() web.Actions {
	c.Heading = "Sign up"
	show := web.Page("session/link", (*EmailVerifications).Show)
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*EmailVerifications]{Show: show.Run, Create: (*EmailVerifications).Create}, web.SensitiveHTML)
}

func (*EmailVerifications) Filters() web.Filters[*EmailVerifications] {
	return web.Filters[*EmailVerifications]{
		{Before: (*EmailVerifications).ensureEnabled},
	}
}

func (c *Invited) verificationRequired() bool {
	return c.MailLinks.Enabled() && c.Brand.VerifyEmailAddresses
}

func (c *EmailVerifications) ensureEnabled(context.Context) (web.Response, error) {
	if !c.verificationRequired() {
		return web.RedirectTo(paths.Join(c.code), 302), nil
	}
	return nil, nil
}

func (c *EmailVerifications) Show(context.Context) (linkForm, error) {
	return c.linkForm(c.FormPath(), "We'll email you a link to finish signing up.")
}

func (c *EmailVerifications) Create(ctx context.Context) (web.Response, error) {
	target := c.FormPath()
	raw, err := web.ParamText(c.Request, "email_address")
	address, addressErr := accounts.VerificationAddress(raw)
	if err != nil || addressErr != nil {
		return c.RedirectAlert(target, "Enter an email address like name@example.com.")
	}
	allowed, err := c.AllowAttempt(ctx, "verify")
	if err == nil && allowed {
		allowed, err = c.allowMail(ctx, "verify", address)
	}
	if err != nil {
		return nil, err
	}
	if !allowed {
		return c.RedirectAlert(target, tooManyRequests)
	}
	if err := accounts.RequestVerification(ctx, c.DB, c.code, address); err != nil {
		return nil, err
	}
	return c.RedirectNotice(target, "Check your email for a link to finish signing up.")
}
