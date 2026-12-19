package authentication

import (
	"context"
	"io/fs"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

type PasswordResetsController struct {
	AccessController
}

func (*PasswordResetsController) Filters() web.Filters[*PasswordResetsController] {
	return web.Filters[*PasswordResetsController]{
		{Skip: "session"},
		{Before: (*PasswordResetsController).loginPage, Only: []string{"New"}},
		{Before: (*PasswordResetsController).throttle, Only: []string{"Create", "Update"}},
	}
}

const resetPage web.View[*PasswordResetsController, resetForm] = "authentication/password_resets/show.html.grail"

var requestResetPage = web.Page("authentication/link", (*PasswordResetsController).New)

func (c PasswordResetsController) actions(files fs.FS) web.Actions {
	c.Heading = "Reset your password"
	c.Views = web.MustLoadApplicationViews(files, requestResetPage, web.WithLayout(resetPage, "layouts/application"))
	return web.BindActions(c, web.Methods[*PasswordResetsController]{
		New:    requestResetPage.Run,
		Create: (*PasswordResetsController).Create,
		Show:   (*PasswordResetsController).Show,
		Update: (*PasswordResetsController).Update,
	}, web.SensitiveHTML)
}

func (c *PasswordResetsController) New(context.Context) (linkForm, error) {
	return c.linkForm(paths.ResetPath, "We'll email you a link to choose a new password.")
}

func (c *PasswordResetsController) reject(message string) (web.Response, error) {
	return c.RedirectAlert(paths.NewReset, message)
}

func (c *PasswordResetsController) throttle(ctx context.Context) (web.Response, error) {
	allowed, err := c.AllowAttempt(ctx, "passwords")
	if err == nil && !allowed {
		return c.reject(tooManyRequests)
	}
	return nil, err
}

func (c *PasswordResetsController) Create(ctx context.Context) (web.Response, error) {
	email, err := web.ParamText(c.Request, "email_address")
	if err != nil {
		form := linkForm{Action: paths.ResetPath, Feedback: controllers.Feedback{Alert: "Check your email address."}}
		return requestResetPage.Render(c, form, http.StatusBadRequest), c.loadBrand(ctx)
	}
	address, err := accounts.NormalizeEmail(email)
	if err != nil {
		return nil, err
	}
	if ok, err := c.allowMail(ctx, "passwords", address); err != nil {
		return nil, err
	} else if !ok {
		return c.reject(tooManyRequests)
	}
	if err := accounts.RequestReset(ctx, c.DB, email); err != nil {
		return nil, err
	}
	return c.RedirectNotice(paths.NewReset, "Check your email for a link to choose a new password.")
}

type resetForm struct{ Action, Email, Error string }

func (c *PasswordResetsController) Show(ctx context.Context) (web.Response, error) {
	return c.edit(ctx, "", http.StatusOK)
}

func (c *PasswordResetsController) edit(ctx context.Context, message string, status int) (web.Response, error) {
	email, err := c.MailLinks.ResetEmail(ctx, c.DB, c.Request.PathValue("token"))
	if err != nil {
		return c.linkFailure(err)
	}
	c.Heading = "Choose a new password"
	form := resetForm{Action: c.Request.URL.EscapedPath(), Email: email, Error: message}
	return web.RenderView(c, resetPage, form, status), c.loadBrand(ctx)
}

func (c *PasswordResetsController) linkFailure(err error) (web.Response, error) {
	if report.IsOnly(err, signed.ErrInvalid) {
		return c.reject("That link has expired. Ask for a new one.")
	}
	return nil, err
}

func (c *PasswordResetsController) Update(ctx context.Context) (web.Response, error) {
	password, err := web.ParamText(c.Request, "password")
	if err != nil {
		return c.edit(ctx, "Enter a password.", http.StatusUnprocessableEntity)
	}
	session, err := c.MailLinks.Reset(ctx, c.DB, c.Request.PathValue("token"), password)
	if report.IsOnly(err, accounts.ErrPassword) {
		return c.edit(ctx, err.Error(), http.StatusUnprocessableEntity)
	}
	if err != nil {
		return c.linkFailure(err)
	}
	return c.Transition(session, "")
}
