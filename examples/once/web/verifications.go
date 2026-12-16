package web

import (
	"context"
	"net/url"
	"time"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type EmailVerifications struct{ Invited }

func (c EmailVerifications) actions() web.Actions {
	c.Heading, c.Paths = "Verify your email", "/"
	show := web.Page("verifications/show", (*EmailVerifications).alert)
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*EmailVerifications]{Show: show.Run, Create: (*EmailVerifications).Create}, web.HTMLOnly)
}

func (*EmailVerifications) Filters() web.Filters[*EmailVerifications] {
	return web.Filters[*EmailVerifications]{
		{Before: (*EmailVerifications).ensureEnabled},
	}
}

func (c *Invited) verificationRequired(ctx context.Context) (bool, error) {
	if !c.Invites.Enabled() {
		return false, nil
	}
	account, err := domain.Accounts.Find(ctx, c.DB, 1)
	return account.VerifyEmailAddresses, err
}

func (c *EmailVerifications) ensureEnabled(ctx context.Context) (web.Response, error) {
	required, err := c.verificationRequired(ctx)
	if err == nil && !required {
		return c.found("/join/" + url.PathEscape(c.Request.PathValue("code"))), nil
	}
	return nil, err
}

func (c *EmailVerifications) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	target := r.URL.EscapedPath()
	raw, err := params.Scalar[string](r.PostForm["email_address"])
	address, normalizeErr := domain.NormalizeEmail(raw)
	if err != nil || normalizeErr != nil || !mailer.ValidAddress(address) || r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		return c.redirectAlert(target, "Enter an email address like name@example.com.")
	}
	for _, limit := range []struct {
		rule web.RateLimit
		key  string
	}{
		{web.RateLimit{Scope: "verify", Max: 10, Within: 3 * time.Minute}, web.RemoteIP(r)},
		{web.RateLimit{Scope: "verify/address", Max: 3, Within: 15 * time.Minute}, address},
	} {
		ok, err := limit.rule.Allow(ctx, c.Limits, limit.key)
		if err != nil {
			return nil, err
		}
		if !ok {
			return c.redirectAlert(target, "Too many requests. Try again in a few minutes.")
		}
	}
	if err := domain.RequestVerification(ctx, c.DB, r.PathValue("code"), address); err != nil {
		return nil, err
	}
	return c.redirectAlert(target, "Check your email for a link to finish signing up.")
}
