package authentication

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/web"
)

type SessionsController struct{ AccessController }

var signInPage = web.Page("authentication/sessions/new", (*SessionsController).New)

func (c SessionsController) actions() web.Actions {
	c.Heading = "Sign in"
	c.LoadViews(signInPage)
	return web.BindActions(c, web.Methods[*SessionsController]{
		New:     signInPage.Run,
		Create:  (*SessionsController).Create,
		Destroy: (*SessionsController).Destroy,
	}, web.HTMLOnly)
}

func (*SessionsController) Filters() web.Filters[*SessionsController] {
	return web.Filters[*SessionsController]{
		{Skip: "session", Only: []string{"New", "Create"}},
		{Before: (*SessionsController).loginPage, Only: []string{"New"}},
		{Before: web.Limit(controllers.Attempts("session"), (*SessionsController).tooMany), Only: []string{"Create"}},
	}
}

func (c *SessionsController) tooMany(ctx context.Context) (web.Response, error) {
	email, _ := web.ParamText(c.Request, "email_address")
	return c.rejectLogin(ctx, http.StatusTooManyRequests, email)
}

type loginForm struct{ Email, Error string }

func (c *SessionsController) New(context.Context) (loginForm, error) {
	return loginForm{Email: c.Query.Get("email_address")}, nil
}

func (c *SessionsController) rejectLogin(ctx context.Context, status int, email string) (web.Response, error) {
	form := loginForm{Email: email, Error: "Check your email address and password."}
	if status == http.StatusTooManyRequests {
		form.Error = "Try again later."
	}
	return signInPage.Render(c, form, status), c.loadBrand(ctx)
}

func (c *SessionsController) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	email, emailErr := web.ParamText(r, "email_address")
	password, passwordErr := web.ParamText(r, "password")
	if emailErr != nil || passwordErr != nil {
		return c.rejectLogin(ctx, http.StatusBadRequest, email)
	}
	token, err := accounts.SignIn(ctx, c.DB, email, password, controllers.SessionCookie.Token(r))
	if errors.Is(err, accounts.ErrUnauthorized) {
		return c.rejectLogin(ctx, http.StatusUnauthorized, email)
	}
	if err != nil {
		return nil, err
	}
	return c.Transition(token, c.ReturnTo("/"))
}

func (c *SessionsController) Destroy(ctx context.Context) (web.Response, error) {
	endpoint, _ := web.ParamText(c.Request, "push_subscription_endpoint")
	if err := accounts.SignOut(ctx, c.Store, controllers.SessionCookie.Token(c.Request), endpoint); err != nil {
		return nil, err
	}
	return c.Transition("", "/")
}

func (*SessionsController) NewPasswordResetPath() string { return paths.NewReset }
