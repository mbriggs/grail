package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Transfers struct{ ApplicationController }

func (c Transfers) actions() web.Actions {
	show := web.Page("session/transfer", (*Transfers).Show).WithoutLayout()
	c.Views = loadViews(show)
	actions := web.BindActions(c, web.Methods[*Transfers]{Show: show.Run, Update: (*Transfers).Update}, web.HTMLOnly)
	actions.Show = noReferrer(actions.Show)
	actions.Update = noReferrer(actions.Update)
	return actions
}

func (*Transfers) Filters() web.Filters[*Transfers] {
	return web.Filters[*Transfers]{{Skip: "session"}}
}

func (c *Transfers) Show(context.Context) (web.Submission, error) {
	return c.Forms().Submission(c.Request.URL.EscapedPath(), "PUT")
}

func (c *Transfers) Update(ctx context.Context) (web.Response, error) {
	r := c.Request
	token, err := domain.AcceptTransfer(ctx, c.DB, r.PathValue("token"), sessionToken(r))
	if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
		return status(http.StatusBadRequest), nil
	}
	if err != nil {
		return nil, err
	}
	return c.transition(token, "/"), nil
}

func (c *ApplicationController) transfer(ctx context.Context, target int64) (string, error) {
	token, err := domain.TransferToken(ctx, c.DB, c.UserID, target)
	if err != nil {
		return "", err
	}
	c.Header().Set("Referrer-Policy", "no-referrer")
	return absoluteURL(c.Request, "/session/transfers/"+token), nil
}
