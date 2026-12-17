package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Access struct {
	ApplicationController
	web.ViewContent
	Brand                 domain.LoginPage
	SupportEmail, Version string
	Joining               bool
}

func newAccess(base ApplicationController) Access {
	return Access{ApplicationController: base, SupportEmail: os.Getenv("SUPPORT_EMAIL"), Version: cmp.Or(os.Getenv("APP_VERSION"), os.Getenv("GIT_REVISION"), "0")}
}

type Sessions struct{ Access }

func (c Sessions) actions() web.Actions {
	c.Heading, c.Paths = "Sign in", "/session"
	login := web.Page("session/new", (*Sessions).New).WithLayout("layouts/panel")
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
		{Before: (*Sessions).loginPage, Only: []string{"New", "Create"}},
	}
}

func (c *Access) loginPage(ctx context.Context) (web.Response, error) {
	page, err := domain.SignInPage(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	if !page.HasUsers && c.Request.PathValue("token") == "" && (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) {
		return c.Redirect("/first_run"), nil
	}
	c.Brand, c.StylesVersion = page, page.StylesVersion
	return nil, nil
}

type loginForm struct{ ReturnTo, Email, Error string }

func (c *Sessions) New(context.Context) (loginForm, error) {
	return loginForm{ReturnTo: c.ReturnTo("/"), Email: c.Request.URL.Query().Get("email_address")}, nil
}

func (c *Sessions) Show(ctx context.Context) (string, error) {
	c.Heading = "Account"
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
	form := loginForm{ReturnTo: c.ReturnTo("/")}
	if !allowed {
		form.Error = "Try again later."
		return web.Render(c, "session/new", form, http.StatusTooManyRequests), nil
	}
	email, emailErr := web.FormText(r, "email_address")
	password, passwordErr := web.FormText(r, "password")
	form.Email = email
	form.Error = "Check your email address and password."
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
	return c.transition(token, form.ReturnTo), nil
}

func (c *Sessions) Destroy(ctx context.Context) (web.Response, error) {
	endpoint, _ := web.FormText(c.Request, "push_subscription_endpoint")
	if err := domain.SignOut(ctx, c.DB, sessionToken(c.Request), endpoint); err != nil {
		return nil, err
	}
	return c.transition("", "/"), nil
}

type linkForm struct{ Action, Message, Error string }

func (f linkForm) Prompt() string { return cmp.Or(f.Error, f.Message) }

func (c *Access) linkForm(action, prompt string) (linkForm, error) {
	flash := c.Alerts.Load(c.Request)
	notice, _ := flash.Get("notice")
	alert, _ := flash.Get("alert")
	return linkForm{action, cmp.Or(notice, prompt), alert}, c.Alerts.Commit(c, c.Request, flash)
}

func (c *Access) redirectNotice(target, message string) (web.Response, error) {
	flash := c.Alerts.Load(c.Request)
	flash.Set("notice", message)
	return c.found(target), c.Alerts.Commit(c, c.Request, flash)
}
