package web

import (
	"context"
	"net/url"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Invited struct{ Registration }

func (*Invited) Filters() web.Filters[*Invited] {
	return web.Filters[*Invited]{
		{Skip: "session"},
		{Before: (*Invited).requireGuest},
		{Before: (*Invited).verifyJoinCode},
	}
}

type Users struct{ Invited }

func (c Users) actions() web.Actions {
	c.Heading = "Sign up"
	show := web.Page("registration/show", (*Users).alert)
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*Users]{Show: show.Run, Create: (*Users).Create}, web.SensitiveHTML)
}

func (*Users) Filters() web.Filters[*Users] {
	return web.Filters[*Users]{
		{Before: (*Users).verifyEmail},
		{Before: (*Users).userParams, Only: []string{"Create"}},
	}
}

func (c *ApplicationController) requireGuest(ctx context.Context) (web.Response, error) {
	_, err := accounts.CurrentViewer(ctx, c.DB, sessionCookie.Token(c.Request))
	if err == nil {
		return web.RedirectTo("/", 302), nil
	}
	if report.IsOnly(err, accounts.ErrUnauthorized) {
		return nil, nil
	}
	return nil, err
}

func (c *Invited) verifyJoinCode(ctx context.Context) (web.Response, error) {
	c.Joining = true
	page, err := accounts.JoinPage(ctx, c.DB, c.Request.PathValue("code"))
	c.Brand, c.StylesVersion = page, page.StylesVersion
	return nil, err
}

func (c *Users) Create(ctx context.Context) (web.Response, error) {
	token, err := c.MailLinks.Join(ctx, c.DB, c.Request.PathValue("code"), c.token, c.input)
	if report.IsOnly(err, accounts.ErrRegistered) {
		return web.RedirectTo("/session/new?email_address="+url.QueryEscape(c.input.Email), 302), nil
	}
	return c.registered(token, err)
}

func (c *Users) verifyEmail(context.Context) (web.Response, error) {
	if !c.verificationRequired() {
		return nil, nil
	}
	target := c.FormPath() + "/email_verification"
	tokens := c.Query["verification_token"]
	if len(tokens) == 0 || (len(tokens) == 1 && tokens[0] == "") {
		return web.RedirectTo(target, 302), nil
	}
	if len(tokens) == 1 {
		c.VerifiedEmail = c.MailLinks.Address(c.Request.PathValue("code"), tokens[0])
		if c.VerifiedEmail != "" {
			c.token = tokens[0]
			return nil, nil
		}
	}
	return c.redirectAlert(target, "That link has expired. Ask for a new one.")
}
