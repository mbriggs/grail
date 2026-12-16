package web

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Sessions struct {
	ApplicationController
	Limits       web.Counter
	ResetEnabled bool
}

func authenticationActions(base ApplicationController) (web.Actions, *web.Actions, error) {
	c := Sessions{ApplicationController: base, Limits: cache.NewMemoryCounters(1 << 20)}
	c.Heading = "Account"
	c.Paths = web.Paths("/session")
	var resets *web.Actions
	if key := os.Getenv("RESET_KEY"); key != "" {
		passwords, err := domain.NewPasswords(key)
		if err != nil {
			return web.Actions{}, nil, errors.New("set RESET_KEY to a hex-encoded 32-byte key")
		}
		c.ResetEnabled = true
		resets = PasswordResets{ApplicationController: base, Links: passwords, Limits: c.Limits}.actions()
	}
	login := web.Page("session/new", (*Sessions).New)
	account := web.Page("session/show", (*Sessions).Show)
	c.Views = loadViews(login, account)
	return web.BindActions(c, web.Methods[*Sessions]{
		New:     login.Run,
		Create:  (*Sessions).Create,
		Destroy: (*Sessions).Destroy,
		Show:    account.Run,
	}, htmlOnly), resets, nil
}

func (*Sessions) Filters() web.Filters[*Sessions] {
	return web.Filters[*Sessions]{{Skip: "session", Only: []string{"New", "Create"}}, {Before: (*Sessions).ensureUser, Only: []string{"New"}}}
}

type loginForm struct{ ReturnTo, Error string }

func (c *Sessions) New(context.Context) (loginForm, error) {
	target := c.Request.URL.Query().Get("return_to")
	if !web.LocalPath(target) {
		target = "/"
	}
	return loginForm{ReturnTo: target}, nil
}

func (c *Sessions) Show(ctx context.Context) (string, error) {
	user, err := domain.Users.Find(ctx, c.DB, c.UserID)
	return user.EmailAddress, err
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
	email, emailErr := params.Scalar[string](r.PostForm["email_address"])
	password, passwordErr := params.Scalar[string](r.PostForm["password"])
	target, _ := params.Scalar[string](r.PostForm["return_to"])
	if !web.LocalPath(target) {
		target = "/"
	}
	form := loginForm{ReturnTo: target, Error: "Check your email address and password."}
	if emailErr != nil || passwordErr != nil || r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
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
	if err := domain.SignOut(ctx, c.DB, sessionToken(c.Request)); err != nil {
		return nil, err
	}
	return c.transition("", "/"), nil
}
