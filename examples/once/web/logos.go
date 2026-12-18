package web

import (
	"context"
	"database/sql"
	"mime/multipart"
	"time"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

var accountCache = web.PublicCache{MaxAge: 5 * time.Minute, StaleWhileRevalidate: 7 * 24 * time.Hour}

type Logos struct{ ApplicationController }

func (c Logos) actions() web.Actions {
	return web.BindActions(c, web.Methods[*Logos]{Show: (*Logos).Show, Destroy: (*Logos).Destroy})
}

func (*Logos) Filters() web.Filters[*Logos] {
	return web.Filters[*Logos]{
		{Skip: "session", Only: []string{"Show"}},
		{Before: (*Logos).requireAdmin, Only: []string{"Destroy"}},
	}
}

func (c *Logos) Show(ctx context.Context) (web.Response, error) {
	small := c.Request.URL.Query().Get("size") == "small"
	data, err := accounts.LogoImage(ctx, c.DB, small)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if preview := storage.Preview(data); preview != nil {
		return accountCache.Serve(c.Request, data, preview), nil
	}
	name := "app-icon.png"
	if small {
		name = "app-icon-192.png"
	}
	data, err = assets.ReadFile("assets/" + name)
	if err != nil {
		return nil, err
	}
	return accountCache.Serve(c.Request, data, storage.Preview(data)), nil
}

func (c *Logos) Destroy(ctx context.Context) (web.Response, error) {
	return c.moderated("/account/edit", accounts.RemoveLogo(ctx, c.DB, c.UserID))
}

func (c *Account) upload(ctx context.Context, file *multipart.FileHeader) (web.Response, error) {
	data, err := web.ReadUpload(file)
	if err != nil {
		return nil, err
	}
	err = accounts.SetLogo(ctx, c.DB, c.UserID, data)
	if err == accounts.ErrLogo {
		return c.redirectAlert("/account/edit", err.Error())
	}
	return c.saved(err)
}
