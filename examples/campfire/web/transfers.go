package web

import (
	"context"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"

	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Transfers struct{ PageController }

func (c Transfers) actions() web.Actions {
	show := web.Page("session/transfer", (*Transfers).Show).WithoutLayout()
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*Transfers]{Show: show.Run, Update: (*Transfers).Update}, web.SensitiveHTML)
}

func (*Transfers) Filters() web.Filters[*Transfers] {
	return web.Filters[*Transfers]{{Skip: "session"}}
}

func (c *Transfers) Show(context.Context) (web.Submission, error) {
	return c.Submission(c.Request.URL.EscapedPath(), "PUT")
}

func (c *Transfers) Update(ctx context.Context) (web.Response, error) {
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
