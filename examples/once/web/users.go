package web

import (
	"context"
	"errors"
	"net/url"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Invited struct{ Registration }

func (*Invited) Filters() web.Filters[*Invited] {
	return web.Filters[*Invited]{
		{Skip: "session"},
		{Before: (*Invited).guestStyles, Only: []string{"Show"}},
		{Before: (*Invited).requireGuest},
		{Before: (*Invited).verifyJoinCode},
	}
}

type Users struct{ Invited }

func (c Users) actions() web.Actions {
	c.Heading = "Sign up"
	show := web.Page("registration/show", (*Users).alert)
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*Users]{Show: show.Run, Create: (*Users).Create}, web.HTMLOnly)
}

func (*Users) Filters() web.Filters[*Users] {
	return web.Filters[*Users]{
		{Before: (*Users).verifyEmail},
		{Before: (*Users).userParams, Only: []string{"Create"}},
	}
}

func (c *ApplicationController) requireGuest(ctx context.Context) (web.Response, error) {
	_, err := domain.Resume(ctx, c.DB, sessionToken(c.Request))
	if err == nil {
		return c.found("/"), nil
	}
	if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
		return nil, nil
	}
	return nil, err
}

func (c *Invited) verifyJoinCode(ctx context.Context) (web.Response, error) {
	c.Header().Set("Referrer-Policy", "no-referrer")
	code := c.Request.PathValue("code")
	_, err := domain.Invitations.Where(domain.Invitations.Code.Eq(code)).First(ctx, c.DB)
	return nil, err
}

func (c *Users) Create(ctx context.Context) (web.Response, error) {
	token, err := c.Invites.Join(ctx, c.DB, c.Request.PathValue("code"), c.token, c.input)
	if report.Single(err) && errors.Is(err, domain.ErrRegistered) {
		return c.found("/session/new?email_address=" + url.QueryEscape(c.input.Email)), nil
	}
	return c.registered(token, err)
}

func (c *Users) verifyEmail(ctx context.Context) (web.Response, error) {
	required, err := c.verificationRequired(ctx)
	if err != nil || !required {
		return nil, err
	}
	token := c.Request.URL.Query().Get("verification_token")
	c.VerifiedEmail = c.Invites.Address(c.Request.PathValue("code"), token)
	if c.VerifiedEmail == "" {
		target := c.FormPath() + "/email_verification"
		if token != "" {
			return c.redirectAlert(target, "That link has expired. Ask for a new one.")
		}
		return c.found(target), nil
	}
	c.token = token
	return nil, nil
}
