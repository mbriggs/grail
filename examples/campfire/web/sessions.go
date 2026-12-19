package web

import (
	"cmp"
	"context"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Access struct {
	PageController
	Brand        accounts.LoginPage
	SupportEmail string
	Joining      bool
}

type Sessions struct{ Access }

var signInPage = web.Page("session/new", (*Sessions).New)

func (c Sessions) actions() web.Actions {
	c.Heading = "Sign in"
	c.Views = loadViews(signInPage)
	return web.BindActions(c, web.Methods[*Sessions]{
		New:     signInPage.Run,
		Create:  (*Sessions).Create,
		Destroy: (*Sessions).Destroy,
	}, web.HTMLOnly)
}

func (*Sessions) Filters() web.Filters[*Sessions] {
	return web.Filters[*Sessions]{
		{Skip: "session", Only: []string{"New", "Create"}},
		{Before: (*Sessions).loginPage, Only: []string{"New"}},
	}
}

func (c *Access) loginPage(ctx context.Context) (web.Response, error) {
	if err := c.loadBrand(ctx); err != nil {
		return nil, err
	}
	if !c.Brand.HasUsers {
		return c.Redirect("/first_run"), nil
	}
	return nil, nil
}

func (c *Access) loadBrand(ctx context.Context) error {
	page, err := accounts.SignInPage(ctx, c.DB)
	if err != nil {
		return err
	}
	c.Brand, c.Branding = page, page.Branding
	return nil
}

type loginForm struct{ Email, Error string }

func (c *Sessions) New(context.Context) (loginForm, error) {
	return loginForm{Email: c.Query.Get("email_address")}, nil
}

func (c *Sessions) rejectLogin(ctx context.Context, status int, email string) (web.Response, error) {
	form := loginForm{Email: email, Error: "Check your email address and password."}
	if status == http.StatusTooManyRequests {
		form.Error = "Try again later."
	}
	return signInPage.Render(c, form, status), c.loadBrand(ctx)
}

func (c *Sessions) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	allowed, err := c.AllowAttempt(ctx, "session")
	if err != nil {
		return nil, err
	}
	email, emailErr := web.ParamText(r, "email_address")
	if !allowed {
		return c.rejectLogin(ctx, http.StatusTooManyRequests, email)
	}
	password, passwordErr := web.ParamText(r, "password")
	if emailErr != nil || passwordErr != nil {
		return c.rejectLogin(ctx, http.StatusBadRequest, email)
	}
	token, err := accounts.SignIn(ctx, c.DB, email, password, controllers.SessionCookie.Token(r))
	if report.IsOnly(err, accounts.ErrUnauthorized) {
		return c.rejectLogin(ctx, http.StatusUnauthorized, email)
	}
	if err != nil {
		return nil, err
	}
	return c.Transition(token, c.ReturnTo("/"))
}

func (c *Sessions) Destroy(ctx context.Context) (web.Response, error) {
	endpoint, _ := web.ParamText(c.Request, "push_subscription_endpoint")
	if err := accounts.SignOut(ctx, c.DB, controllers.SessionCookie.Token(c.Request), endpoint); err != nil {
		return nil, err
	}
	return c.Transition("", "/")
}

const tooManyRequests = "Too many requests. Try again in a few minutes."

type linkForm struct {
	Action, Message string
	controllers.Feedback
}

func (f linkForm) Prompt() string { return cmp.Or(f.Alert, f.Notice, f.Message) }

func (c *Access) linkForm(action, prompt string) (linkForm, error) {
	return linkForm{action, prompt, c.Feedback()}, nil
}
