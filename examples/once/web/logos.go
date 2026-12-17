package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"mime/multipart"
	"net/http"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type Logos struct{ ApplicationController }

func (c Logos) actions() web.Actions {
	return web.BindActions(c, web.Methods[*Logos]{Show: (*Logos).Show, Destroy: (*Logos).Destroy})
}

func (*Logos) Filters() web.Filters[*Logos] {
	return web.Filters[*Logos]{{Skip: "session", Only: []string{"Show"}}}
}

func (c *Logos) Show(ctx context.Context) (web.Response, error) {
	small := c.Request.URL.Query().Get("size") == "small"
	data, err := domain.LogoImage(ctx, c.DB, small)
	if err == sql.ErrNoRows {
		name := "app-icon.png"
		if small {
			name = "app-icon-192.png"
		}
		data, err = assets.ReadFile("assets/" + name)
	}
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error {
		w.Header().Set("Cache-Control", "public, max-age=300, stale-while-revalidate=604800")
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
		storage.ServePNG(w, c.Request, bytes.NewReader(data))
		return nil
	}, nil
}

func (c *Logos) Destroy(ctx context.Context) (web.Response, error) {
	return c.moderated("/account/edit", domain.RemoveLogo(ctx, c.DB, c.UserID))
}

func (c *Account) upload(ctx context.Context, file *multipart.FileHeader) (web.Response, error) {
	user, err := domain.Users.Find(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	if user.Role != "administrator" {
		return status(403), nil
	}
	data, err := web.ReadUpload(file)
	if err != nil {
		return nil, err
	}
	err = domain.SetLogo(ctx, c.DB, c.UserID, data)
	if err == domain.ErrLogo {
		return c.redirectAlert("/account/edit", err.Error())
	}
	return c.moderated("/account/edit", err)
}
