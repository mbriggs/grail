package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/web"
)

type CustomStyles struct{ ApplicationController }

func (c CustomStyles) actions() web.Actions {
	c.Heading, c.Paths = "Custom CSS", "/account/edit"
	edit := web.Page("account/styles", (*CustomStyles).Edit).WithLayout("layouts/panel")
	c.Views = loadViews(edit)
	return web.BindActions(c, web.Methods[*CustomStyles]{Show: (*CustomStyles).Show, Edit: edit.Run, Update: (*CustomStyles).Update})
}

func (*CustomStyles) Filters() web.Filters[*CustomStyles] {
	return web.Filters[*CustomStyles]{
		{Skip: "session", Only: []string{"Show"}},
		{Before: (*CustomStyles).requireAdmin, Except: []string{"Show"}},
	}
}

func (c *CustomStyles) Show(ctx context.Context) (web.Response, error) {
	css, err := accounts.Styles(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	return accountCache.Serve(c.Request, []byte(css), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(css))
	}), nil
}

type stylePage struct{ CSS, Notice string }

func (c *CustomStyles) Edit(ctx context.Context) (stylePage, error) {
	css, err := accounts.Styles(ctx, c.DB)
	if err != nil {
		return stylePage{}, err
	}
	return stylePage{css, c.feedback().Notice}, nil
}

func (c *CustomStyles) Update(ctx context.Context) (web.Response, error) {
	css, err := web.FormText(c.Request, "account[custom_styles]")
	if err != nil {
		return web.Head(400), nil
	}
	const edit = "/account/custom_styles/edit"
	if err := accounts.SetStyles(ctx, c.DB, c.UserID, css); err != nil {
		return c.moderated(edit, err)
	}
	return c.redirectNotice(edit, "✓")
}
