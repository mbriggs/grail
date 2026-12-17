package web

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type Attachments struct{ ApplicationController }

func (c *Attachments) Show(ctx context.Context) (web.Response, error) {
	room, err := web.PathID(c.Request, "room")
	if err != nil {
		return nil, err
	}
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	query := c.Request.URL.Query()
	ref := domain.MessageRef{Viewer: c.UserID, Room: room, ID: id}
	if query.Has("quote") {
		token, err := ref.Quote(ctx, c.DB, query.Get("quote"))
		if err != nil {
			return nil, err
		}
		return func(w http.ResponseWriter) error {
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, err := w.Write([]byte(token))
			return err
		}, nil
	}
	if query.Has("preview") {
		var data []byte
		if query.Has("file") {
			data, err = ref.QuotedPreview(ctx, c.DB, query.Get("file"))
		} else {
			data, err = ref.Preview(ctx, c.DB)
		}
		if err != nil {
			return nil, err
		}
		serve := storage.Preview(data)
		if serve == nil {
			return nil, sql.ErrNoRows
		}
		return web.Stream(func(w http.ResponseWriter) { serve(w, c.Request) }), nil
	}
	if query.Has("playable") {
		src, err := ref.Playback(ctx, c.DB)
		if err != nil {
			return nil, err
		}
		return web.Stream(func(w http.ResponseWriter) { storage.ServeMP4(w, c.Request, src) }), nil
	}
	name, src, err := ref.File(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	return web.Stream(func(w http.ResponseWriter) {
		storage.ServeDownload(w, c.Request, name, src)
	}), nil
}
