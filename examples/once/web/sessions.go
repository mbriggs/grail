package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Access struct {
	ApplicationController
	Brand        accounts.LoginPage
	SupportEmail string
	Joining      bool
}

type Sessions struct{ Access }

var signInPage = web.Page("session/new", (*Sessions).New).WithLayout("layouts/panel")

func (c Sessions) actions() web.Actions {
	c.Heading, c.Paths = "Sign in", "/session"
	account := web.Page("session/show", (*Sessions).Show)
	c.Views = loadViews(signInPage, account)
	return web.BindActions(c, web.Methods[*Sessions]{
		New:     signInPage.Run,
		Create:  (*Sessions).Create,
		Destroy: (*Sessions).Destroy,
		Show:    account.Run,
	}, web.HTMLOnly)
}

func (*Sessions) Filters() web.Filters[*Sessions] {
	return web.Filters[*Sessions]{
		{Skip: "session", Only: []string{"New", "Create"}},
		{Before: (*Sessions).loginPage, Only: []string{"New"}},
	}
}

func (c *Access) loginPage(ctx context.Context) (web.Response, error) {
	page, err := accounts.SignInPage(ctx, c.DB)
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
	user, err := accounts.Users.Find(ctx, c.DB, c.UserID)
	return cmp.Or(user.Email(), user.Name), err
}

func (c *Sessions) rejectLogin(ctx context.Context, status int, email string) (web.Response, error) {
	if response, err := c.loginPage(ctx); response != nil || err != nil {
		return response, err
	}
	form := loginForm{ReturnTo: c.ReturnTo("/"), Email: email, Error: "Check your email address and password."}
	if status == http.StatusTooManyRequests {
		form.Error = "Try again later."
	}
	return signInPage.Render(c, form, status), nil
}

func (c *Sessions) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	allowed, err := c.allowAttempt(ctx, "session")
	if err != nil {
		return nil, err
	}
	if !allowed {
		return c.rejectLogin(ctx, http.StatusTooManyRequests, "")
	}
	email, emailErr := web.FormText(r, "email_address")
	password, passwordErr := web.FormText(r, "password")
	if emailErr != nil || passwordErr != nil {
		return c.rejectLogin(ctx, http.StatusBadRequest, email)
	}
	token, err := accounts.SignIn(ctx, c.DB, email, password, sessionCookie.Token(r))
	if report.Single(err) && errors.Is(err, accounts.ErrUnauthorized) {
		return c.rejectLogin(ctx, http.StatusUnauthorized, email)
	}
	if err != nil {
		return nil, err
	}
	return c.transition(token, c.ReturnTo("/"))
}

func (c *Sessions) Destroy(ctx context.Context) (web.Response, error) {
	endpoint, _ := web.FormText(c.Request, "push_subscription_endpoint")
	if err := accounts.SignOut(ctx, c.DB, sessionCookie.Token(c.Request), endpoint); err != nil {
		return nil, err
	}
	return c.transition("", "/")
}

type linkForm struct{ Action, Message, Error string }

func (f linkForm) Prompt() string { return cmp.Or(f.Error, f.Message) }

func (c *Access) linkForm(action, prompt string) (linkForm, error) {
	messages, err := c.feedback()
	return linkForm{action, cmp.Or(messages.Notice, prompt), messages.Alert}, err
}
