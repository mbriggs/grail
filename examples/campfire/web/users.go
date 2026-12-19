package web

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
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
	}
}

func (c *PageController) requireGuest(ctx context.Context) (web.Response, error) {
	_, err := accounts.CurrentViewer(ctx, c.DB, controllers.SessionCookie.Token(c.Request))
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
	c.code = c.Request.PathValue(inviteParam)
	page, err := accounts.JoinPage(ctx, c.DB, c.code)
	c.Brand, c.Branding = page, page.Branding
	return nil, err
}

func (c *Users) Create(ctx context.Context) (web.Response, error) {
	return c.register(func(input accounts.Registration) (string, error) {
		return c.MailLinks.Join(ctx, c.DB, c.code, c.token, input)
	})
}

func (c *Users) verifyEmail(context.Context) (web.Response, error) {
	if !c.verificationRequired() {
		return nil, nil
	}
	target := c.FormPath() + "/" + paths.EmailVerification
	tokens := c.Query[paths.VerificationToken]
	if len(tokens) == 0 || (len(tokens) == 1 && tokens[0] == "") {
		return web.RedirectTo(target, 302), nil
	}
	if len(tokens) == 1 {
		c.VerifiedEmail = c.MailLinks.Address(c.code, tokens[0])
		if c.VerifiedEmail != "" {
			c.token = tokens[0]
			return nil, nil
		}
	}
	return c.RedirectAlert(target, "That link has expired. Ask for a new one.")
}
