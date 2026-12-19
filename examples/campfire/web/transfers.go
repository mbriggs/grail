package web

import (
	"context"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Transfers struct{ ApplicationController }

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
	token, err := accounts.AcceptTransfer(ctx, c.DB, r.PathValue("token"), sessionCookie.Token(r))
	if report.IsOnly(err, accounts.ErrUnauthorized) {
		return web.Head(http.StatusBadRequest), nil
	}
	if err != nil {
		return nil, err
	}
	return c.transition(token, "")
}

func (c *ApplicationController) transfer(ctx context.Context, target int64) (sharedLink, error) {
	token, err := accounts.TransferToken(ctx, c.DB, c.UserID, target)
	if err != nil {
		return sharedLink{}, err
	}
	c.Header().Set("Referrer-Policy", "no-referrer")
	return sharedLink{
		ID: "session_transfer_url", Private: true, Recovery: target != c.UserID,
		URL: c.AbsoluteURL(paths.Transfer(token)), Label: "auto-login link",
		Title: "Your sign-in link", Text: "This private link signs you in to Campfire. Do not share it with anyone else.",
	}, nil
}
