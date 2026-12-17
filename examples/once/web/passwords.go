package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

type PasswordResets struct {
	Access
	Links domain.Passwords
}

func (*PasswordResets) Filters() web.Filters[*PasswordResets] {
	return web.Filters[*PasswordResets]{
		{Skip: "session"},
		{Before: (*PasswordResets).loginPage},
		{Before: (*PasswordResets).throttle, Only: []string{"Create", "Update"}},
	}
}

const resetPage web.View[*PasswordResets, resetForm] = "passwords/show.html.grail"

func (c PasswordResets) actions() web.Actions {
	c.Heading = "Reset your password"
	start := web.Page("passwords/new", (*PasswordResets).New).WithLayout("layouts/panel")
	c.Views = loadViews(start, web.WithLayout(resetPage, "layouts/panel"))
	return web.BindActions(c, web.Methods[*PasswordResets]{
		New:    start.Run,
		Create: (*PasswordResets).Create,
		Show:   (*PasswordResets).Show,
		Update: (*PasswordResets).Update,
	}, privateHTML)
}

// Set the policy outside staged rendering so errors also protect link tokens.
func privateHTML(next http.HandlerFunc) http.HandlerFunc {
	html := web.HTMLOnly(next)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		html(w, r)
	}
}

type recoveryForm struct{ Message, Error string }

func (f recoveryForm) Prompt() string {
	return cmp.Or(f.Error, f.Message, "We'll email you a link to choose a new password.")
}

func (c *PasswordResets) New(context.Context) (recoveryForm, error) {
	flash := c.Alerts.Load(c.Request)
	message, _ := flash.Get("notice")
	alert, _ := flash.Get("alert")
	return recoveryForm{Message: message, Error: alert}, c.Alerts.Commit(c, c.Request, flash)
}

func (c *PasswordResets) reject(message string) (web.Response, error) {
	return c.redirectAlert("/session/password_resets/new", message)
}

func (c *PasswordResets) throttle(ctx context.Context) (web.Response, error) {
	limit := web.RateLimit{Scope: "passwords", Max: 10, Within: 3 * time.Minute}
	allowed, err := limit.Allow(ctx, c.Limits, web.RemoteIP(c.Request))
	if err == nil && !allowed {
		return c.reject("Too many requests. Try again in a few minutes.")
	}
	return nil, err
}

func (c *PasswordResets) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	email, err := web.FormText(r, "email_address")
	if err != nil {
		return web.Render(c, "passwords/new", recoveryForm{Error: "Check your email address."}, http.StatusBadRequest), nil
	}
	address, err := domain.NormalizeEmail(email)
	if err != nil {
		return nil, err
	}
	byAddress := web.RateLimit{Scope: "passwords/address", Max: 3, Within: 15 * time.Minute}
	if ok, err := byAddress.Allow(ctx, c.Limits, address); err != nil {
		return nil, err
	} else if !ok {
		return c.reject("Too many requests. Try again in a few minutes.")
	}
	env := job.CurrentEnvironment(ctx)
	env.RequestID = web.RequestID(ctx)
	ctx, err = job.WithEnvironment(ctx, env)
	if err != nil {
		return nil, err
	}
	if err := domain.RequestReset(ctx, c.DB, email); err != nil {
		return nil, err
	}
	flash := c.Alerts.Load(r)
	flash.Set("notice", "Check your email for a link to choose a new password.")
	return c.found("/session/password_resets/new"), c.Alerts.Commit(c, r, flash)
}

type resetForm struct{ Action, Email, Error string }

func (c *PasswordResets) Show(ctx context.Context) (web.Response, error) {
	return c.edit(ctx, "", http.StatusOK)
}

func (c *PasswordResets) edit(ctx context.Context, message string, status int) (web.Response, error) {
	email, err := c.Links.ResetEmail(ctx, c.DB, c.Request.PathValue("token"))
	if err != nil {
		return c.linkFailure(err)
	}
	c.Heading = "Choose a new password"
	form := resetForm{Action: c.Request.URL.EscapedPath(), Email: email, Error: message}
	return web.RenderView(c, resetPage, form, status), nil
}

func (c *PasswordResets) linkFailure(err error) (web.Response, error) {
	if report.Single(err) && errors.Is(err, signed.ErrInvalid) {
		return c.reject("That link has expired. Ask for a new one.")
	}
	return nil, err
}

func (c *PasswordResets) Update(ctx context.Context) (web.Response, error) {
	password, err := web.FormText(c.Request, "password")
	if err != nil {
		return c.edit(ctx, "Enter a password.", http.StatusUnprocessableEntity)
	}
	session, err := c.Links.Reset(ctx, c.DB, c.Request.PathValue("token"), password)
	if report.Single(err) && errors.Is(err, domain.ErrPassword) {
		return c.edit(ctx, err.Error(), http.StatusUnprocessableEntity)
	}
	if err != nil {
		return c.linkFailure(err)
	}
	return c.transition(session, "/"), nil
}
