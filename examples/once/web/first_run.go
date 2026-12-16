package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type FirstRuns struct {
	ApplicationController
	Alerts      *web.FlashStore[string]
	Join        bool
	Destination string
}

func (*FirstRuns) Filters() web.Filters[*FirstRuns] {
	return web.Filters[*FirstRuns]{{Skip: "session"}, {Before: (*FirstRuns).preventRepeats}}
}

func (c *FirstRuns) preventRepeats(ctx context.Context) (web.Response, error) {
	if c.Join {
		_, err := domain.Resume(ctx, c.DB, sessionToken(c.Request))
		if err == nil {
			return found(c.Request, "/"), nil
		}
		if !report.Single(err) || !errors.Is(err, domain.ErrUnauthorized) {
			return nil, err
		}
		code := c.Request.PathValue("code")
		if _, err := domain.Invitations.Where(domain.Invitations.Code.Eq(code)).First(ctx, c.DB); err != nil {
			return nil, err
		}
		c.Destination = "/join/" + url.PathEscape(code)
		c.Header().Set("Referrer-Policy", "no-referrer")
		return nil, nil
	}
	c.Destination = "/first_run"
	exists, err := domain.Accounts.Exists(ctx, c.DB)
	if exists {
		return found(c.Request, "/"), nil
	}
	return nil, err
}

func found(r *http.Request, target string) web.Response {
	return func(w http.ResponseWriter) error { return web.Redirect(w, r, target, http.StatusFound) }
}

func (c *FirstRuns) Show(context.Context) (string, error) {
	flash := c.Alerts.Load(c.Request)
	alert, _ := flash.Get("alert")
	return alert, c.Alerts.Commit(c, c.Request, flash)
}

func (c *FirstRuns) reject(alert string) (web.Response, error) {
	flash := c.Alerts.Load(c.Request)
	flash.Set("alert", alert)
	return found(c.Request, c.Destination), c.Alerts.Commit(c, c.Request, flash)
}

func (c *FirstRuns) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	var input domain.Registration
	for key, dest := range map[string]*string{"user[name]": &input.Name, "user[email_address]": &input.Email, "user[password]": &input.Password} {
		v, err := params.Scalar[string](r.PostForm[key])
		if err != nil || r.MultipartForm != nil && len(r.MultipartForm.File[key]) != 0 {
			return c.reject(domain.ErrRegistration.Error())
		}
		*dest = v
	}
	const invalid = "Avatar is too large or can't be read"
	file, ok := web.SingleFile(r, "user[avatar]", 1<<20)
	if !ok {
		return c.reject(invalid)
	}
	if file != nil {
		f, err := file.Open()
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil {
			return nil, err
		}
		input.Avatar = storage.Thumbnail(data, 512, 512)
		if input.Avatar == nil {
			return c.reject(invalid)
		}
	}
	var token string
	var err error
	if c.Join {
		token, err = domain.Join(ctx, c.DB, c.Request.PathValue("code"), input)
		if report.Single(err) && errors.Is(err, domain.ErrRegistered) {
			return found(r, "/session/new?email_address="+url.QueryEscape(input.Email)), nil
		}
	} else {
		token, err = domain.SetUp(ctx, c.DB, input)
	}
	if report.Single(err) && errors.Is(err, domain.ErrRegistration) {
		return c.reject(err.Error())
	}
	if err != nil {
		return nil, err
	}
	if token == "" {
		return found(r, "/"), nil
	}
	return transition(r, token, "/"), nil
}
