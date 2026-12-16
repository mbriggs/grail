package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	domain "github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

type PasswordResets struct {
	ApplicationController
	Limits web.Counter
	Links  domain.Passwords
	Alerts *web.FlashStore[string]
}

func (*PasswordResets) Filters() web.Filters[*PasswordResets] {
	return web.Filters[*PasswordResets]{{Skip: "session", Only: []string{"New", "Create", "Edit", "Update"}},
		{Before: (*PasswordResets).ensureUser, Only: []string{"New"}},
		{Before: (*PasswordResets).throttle, Only: []string{"Create", "Update"}},
	}
}

func (c PasswordResets) actions() *web.Actions {
	c.Heading = "Reset password"
	c.Paths = web.Paths("/session/new")
	start := web.Page("passwords/new", (*PasswordResets).New)
	edit := web.Page("passwords/edit", (*PasswordResets).Edit)
	c.Views = loadViews(start, edit)
	type action = func(*PasswordResets, context.Context) (web.Response, error)
	protected := func(run action) action {
		return func(p *PasswordResets, ctx context.Context) (web.Response, error) {
			response, err := run(p, ctx)
			if report.Single(err) && errors.Is(err, signed.ErrInvalid) {
				return p.notice("That link has expired. Ask for a new one.")
			}
			return response, err
		}
	}
	actions := web.BindActions(c, web.Methods[*PasswordResets]{
		New:    start.Run,
		Create: (*PasswordResets).Create,
		Edit:   protected(edit.Run),
		Update: protected((*PasswordResets).Update),
	}, htmlOnly)
	actions.Edit = noReferrer(actions.Edit)
	actions.Update = noReferrer(actions.Update)
	return &actions
}

func noReferrer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		next(w, r)
	}
}

func (c *PasswordResets) notice(message string) (web.Response, error) {
	flash := c.Alerts.Load(c.Request)
	flash.Set("alert", message)
	return found(c.Request, "/session/password_resets/new"), c.Alerts.Commit(c, c.Request, flash)
}

func (c *PasswordResets) New(context.Context) (string, error) {
	flash := c.Alerts.Load(c.Request)
	message, _ := flash.Get("alert")
	return message, c.Alerts.Commit(c, c.Request, flash)
}

func (c *PasswordResets) throttle(ctx context.Context) (web.Response, error) {
	limit := web.RateLimit{Scope: "passwords", Max: 10, Within: 3 * time.Minute}
	allowed, err := limit.Allow(ctx, c.Limits, web.RemoteIP(c.Request))
	if err == nil && !allowed {
		return c.notice("Too many requests. Try again in a few minutes.")
	}
	return nil, err
}

func (c *PasswordResets) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	email, err := params.Scalar[string](r.PostForm["email_address"])
	if err != nil || r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		return web.Render(c, "passwords/new", "Check your email address.", http.StatusBadRequest), nil
	}
	address, err := domain.NormalizeEmail(email)
	if err != nil {
		return nil, err
	}
	byAddress := web.RateLimit{Scope: "passwords/address", Max: 3, Within: 15 * time.Minute}
	if ok, err := byAddress.Allow(ctx, c.Limits, address); err != nil {
		return nil, err
	} else if !ok {
		return c.notice("Too many requests. Try again in a few minutes.")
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
	return c.notice("Check your email for a link to choose a new password.")
}

type resetForm struct{ Action, Error string }

func (c *PasswordResets) Edit(ctx context.Context) (resetForm, error) {
	token := c.Request.PathValue("token")
	if err := c.Links.Check(ctx, c.DB, token); err != nil {
		return resetForm{}, err
	}
	return resetForm{Action: "/session/password_resets/" + token}, nil
}

func (c *PasswordResets) Update(ctx context.Context) (web.Response, error) {
	r := c.Request
	password, a := params.Scalar[string](r.PostForm["password"])

	message := "Enter a password."
	if a == nil && (r.MultipartForm == nil || len(r.MultipartForm.File) == 0) {
		session, err := c.Links.Reset(ctx, c.DB, r.PathValue("token"), password)
		if err == nil {
			return transition(r, session, "/"), nil
		}
		if !report.Single(err) || !errors.Is(err, domain.ErrPassword) {
			return nil, err
		}
		message = err.Error()
	}
	form, err := c.Edit(ctx)
	if err != nil {
		return nil, err
	}
	form.Error = message
	return web.Render(c, "passwords/edit", form, http.StatusUnprocessableEntity), nil
}
