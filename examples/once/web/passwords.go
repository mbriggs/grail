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
}

func (*PasswordResets) Filters() web.Filters[*PasswordResets] {
	return web.Filters[*PasswordResets]{{Skip: "session", Only: []string{"New", "Create", "Edit", "Update"}}}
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
				return p.Redirect("/passwords/new?expired=1"), nil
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

func (c *PasswordResets) New(context.Context) (string, error) {
	query := c.Request.URL.Query()
	if query.Has("expired") {
		return "Request a new link. This one is invalid or expired.", nil
	}
	if query.Has("sent") {
		return "If that account exists, we will send a reset link.", nil
	}
	return "", nil
}

func (c *PasswordResets) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	limit := web.RateLimit{Scope: "passwords", Max: 10, Within: 3 * time.Minute}
	allowed, err := limit.Allow(ctx, c.Limits, web.RemoteIP(r))
	if err != nil {
		return nil, err
	}
	if !allowed {
		return web.Render(c, "passwords/new", "Try again later.", http.StatusTooManyRequests), nil
	}
	email, err := params.Scalar[string](r.PostForm["email_address"])
	if err != nil || r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		return web.Render(c, "passwords/new", "Check your email address.", http.StatusBadRequest), nil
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
	return c.Redirect("/passwords/new?sent=1"), nil
}

type resetForm struct{ Action, Error string }

func (c *PasswordResets) Edit(ctx context.Context) (resetForm, error) {
	token := c.Request.PathValue("token")
	if err := c.Links.Check(ctx, c.DB, token); err != nil {
		return resetForm{}, err
	}
	return resetForm{Action: "/passwords/" + token}, nil
}

func (c *PasswordResets) Update(ctx context.Context) (web.Response, error) {
	r := c.Request
	password, a := params.Scalar[string](r.PostForm["password"])
	confirm, b := params.Scalar[string](r.PostForm["password_confirmation"])
	message := "Enter matching passwords."
	if a == nil && b == nil && password == confirm && (r.MultipartForm == nil || len(r.MultipartForm.File) == 0) {
		err := c.Links.Reset(ctx, c.DB, r.PathValue("token"), password)
		if err == nil {
			return transition(r, "", "/session/new"), nil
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
