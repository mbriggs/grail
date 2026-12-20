package account

import (
	"context"
	"database/sql"
	"io/fs"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

var accountCache = web.PublicCache{MaxAge: 5 * time.Minute, StaleWhileRevalidate: 7 * 24 * time.Hour}

type LogosController struct{ BaseController }

func (c LogosController) actions() web.Actions {
	return web.BindActions(c, web.Methods[*LogosController]{Show: (*LogosController).Show, Destroy: (*LogosController).Destroy})
}

func (*LogosController) Filters() web.Filters[*LogosController] {
	return web.Filters[*LogosController]{
		{Skip: "session", Only: []string{"Show"}},
		{Before: (*LogosController).requireAdmin, Only: []string{"Destroy"}},
	}
}

func (c *LogosController) Show(ctx context.Context) (web.Response, error) {
	small := c.Query.Get("size") == "small"
	data, err := accounts.LogoImage(ctx, c.DB, small)
	if err != nil && !report.IsOnly(err, sql.ErrNoRows) {
		return nil, err
	}
	if preview := storage.Preview(data); preview != nil {
		return accountCache.Serve(c.Request, data, preview), nil
	}
	name := "app-icon.png"
	if small {
		name = "app-icon-192.png"
	}
	data, err = fs.ReadFile(c.Files, "assets/"+name)
	if err != nil {
		return nil, err
	}
	return accountCache.Serve(c.Request, data, storage.Preview(data)), nil
}

func (c *LogosController) Destroy(ctx context.Context) (web.Response, error) {
	return c.moderated(paths.EditAccount, accounts.RemoveLogo(ctx, c.DB, c.UserID))
}
