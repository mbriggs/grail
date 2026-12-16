package web

import (
	"context"
	"errors"
	"net/url"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Users struct{ Registration }

func (c Users) actions() web.Actions {
	c.Heading = "Sign up"
	show := web.Page("registration/show", (*Users).alert)
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*Users]{Show: show.Run, Create: (*Users).Create}, htmlOnly)
}

func (*Users) Filters() web.Filters[*Users] {
	return web.Filters[*Users]{
		{Skip: "session"},
		{Before: (*Users).requireGuest},
		{Before: (*Users).verifyJoinCode},
		{Before: (*Users).userParams, Only: []string{"Create"}},
	}
}

func (c *Users) requireGuest(ctx context.Context) (web.Response, error) {
	_, err := domain.Resume(ctx, c.DB, sessionToken(c.Request))
	if err == nil {
		return c.found("/"), nil
	}
	if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
		return nil, nil
	}
	return nil, err
}

func (c *Users) verifyJoinCode(ctx context.Context) (web.Response, error) {
	c.Header().Set("Referrer-Policy", "no-referrer")
	code := c.Request.PathValue("code")
	_, err := domain.Invitations.Where(domain.Invitations.Code.Eq(code)).First(ctx, c.DB)
	return nil, err
}

func (c *Users) Create(ctx context.Context) (web.Response, error) {
	token, err := domain.Join(ctx, c.DB, c.Request.PathValue("code"), c.input)
	if report.Single(err) && errors.Is(err, domain.ErrRegistered) {
		return c.found("/session/new?email_address=" + url.QueryEscape(c.input.Email)), nil
	}
	return c.registered(token, err)
}
