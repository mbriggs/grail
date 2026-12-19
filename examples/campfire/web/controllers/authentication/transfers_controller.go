package authentication

import (
	"context"
	"io/fs"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type TransfersController struct {
	controllers.ApplicationController
}

func (c TransfersController) actions(files fs.FS) web.Actions {
	show := web.Page("authentication/transfers/show", (*TransfersController).Show).WithoutLayout()
	c.Views = web.MustLoadApplicationViews(files, show)
	return web.BindActions(c, web.Methods[*TransfersController]{Show: show.Run, Update: (*TransfersController).Update}, web.SensitiveHTML)
}

func (*TransfersController) Filters() web.Filters[*TransfersController] {
	return web.Filters[*TransfersController]{{Skip: "session"}}
}

func (c *TransfersController) Show(context.Context) (web.Submission, error) {
	return c.Submission(c.Request.URL.EscapedPath(), "PUT")
}

func (c *TransfersController) Update(ctx context.Context) (web.Response, error) {
	r := c.Request
	token, err := accounts.AcceptTransfer(ctx, c.DB, r.PathValue("token"), controllers.SessionCookie.Token(r))
	if report.IsOnly(err, accounts.ErrUnauthorized) {
		return web.Head(http.StatusBadRequest), nil
	}
	if err != nil {
		return nil, err
	}
	return c.Transition(token, "")
}
