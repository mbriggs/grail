package web

import (
	"context"
	"net/url"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/web"
)

type EmailVerifications struct{ Invited }

func (c EmailVerifications) actions() web.Actions {
	c.Heading = "Sign up"
	show := web.Page("session/link", (*EmailVerifications).Show).WithLayout("layouts/panel")
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*EmailVerifications]{Show: show.Run, Create: (*EmailVerifications).Create}, privateHTML)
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
		return c.found("/join/" + url.PathEscape(c.Request.PathValue("code"))), nil
	}
	return nil, nil
}

func (c *EmailVerifications) Show(context.Context) (linkForm, error) {
	return c.linkForm(c.FormPath(), "We'll email you a link to finish signing up.")
}

func (c *EmailVerifications) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	target := r.URL.EscapedPath()
	raw, err := web.FormText(r, "email_address")
	address, normalizeErr := accounts.NormalizeEmail(raw)
	if err != nil || normalizeErr != nil || !mailer.ValidAddress(address) {
		return c.redirectAlert(target, "Enter an email address like name@example.com.")
	}
	allowed, err := c.allowAttempt(ctx, "verify")
	if err == nil && allowed {
		allowed, err = c.allowMail(ctx, "verify", address)
	}
	if err != nil {
		return nil, err
	}
	if !allowed {
		return c.redirectAlert(target, "Too many requests. Try again in a few minutes.")
	}
	if err := accounts.RequestVerification(ctx, c.DB, r.PathValue("code"), address); err != nil {
		return nil, err
	}
	return c.redirectNotice(target, "Check your email for a link to finish signing up.")
}
