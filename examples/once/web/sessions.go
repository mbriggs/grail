package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Sessions struct{ ApplicationController }

func (c Sessions) actions() web.Actions {
	c.Heading, c.Paths = "Account", "/session"
	login := web.Page("session/new", (*Sessions).New)
	account := web.Page("session/show", (*Sessions).Show)
	c.Views = loadViews(login, account)
	return web.BindActions(c, web.Methods[*Sessions]{
		New:     login.Run,
		Create:  (*Sessions).Create,
		Destroy: (*Sessions).Destroy,
		Show:    account.Run,
	}, web.HTMLOnly)
}

func (*Sessions) Filters() web.Filters[*Sessions] {
	return web.Filters[*Sessions]{
		{Skip: "session", Only: []string{"New", "Create"}},
		{Before: (*Sessions).guestStyles, Only: []string{"New", "Create"}},
		{Before: (*Sessions).ensureUser, Only: []string{"New"}},
	}
}

type loginForm struct{ ReturnTo, Email, Error string }

func (c *Sessions) New(context.Context) (loginForm, error) {
	target := c.Request.URL.Query().Get("return_to")
	if !web.LocalPath(target) {
		target = "/"
	}
	return loginForm{ReturnTo: target, Email: c.Request.URL.Query().Get("email_address")}, nil
}

func (c *Sessions) Show(ctx context.Context) (string, error) {
	user, err := domain.Users.Find(ctx, c.DB, c.UserID)
	return cmp.Or(user.Email(), user.Name), err
}

func (c *Sessions) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	limit := web.RateLimit{Scope: "session", Max: 10, Within: 3 * time.Minute}
	allowed, err := limit.Allow(ctx, c.Limits, web.RemoteIP(r))
	if err != nil {
		return nil, err
	}
	if !allowed {
		return web.Render(c, "session/new", loginForm{Error: "Try again later."}, http.StatusTooManyRequests), nil
	}
	email, emailErr := web.FormText(r, "email_address")
	password, passwordErr := web.FormText(r, "password")
	target, _ := web.FormText(r, "return_to")
	if !web.LocalPath(target) {
		target = "/"
	}
	form := loginForm{ReturnTo: target, Email: email, Error: "Check your email address and password."}
	if emailErr != nil || passwordErr != nil {
		return web.Render(c, "session/new", form, http.StatusBadRequest), nil
	}
	token, err := domain.SignIn(ctx, c.DB, email, password, sessionToken(r))
	if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
		return web.Render(c, "session/new", form, http.StatusUnauthorized), nil
	}
	if err != nil {
		return nil, err
	}
	return c.transition(token, target), nil
}

func (c *Sessions) Destroy(ctx context.Context) (web.Response, error) {
	endpoint, _ := web.FormText(c.Request, "push_subscription_endpoint")
	if err := domain.SignOut(ctx, c.DB, sessionToken(c.Request), endpoint); err != nil {
		return nil, err
	}
	return c.transition("", "/"), nil
}
