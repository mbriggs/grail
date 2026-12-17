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
	preview := c.Request.URL.Query().Has("preview")
	ref := domain.MessageRef{Viewer: c.UserID, Room: room, ID: id}
	if preview {
		data, err := ref.Preview(ctx, c.DB)
		if err != nil {
			return nil, err
		}
		serve := storage.Preview(data)
		if serve == nil {
			return nil, sql.ErrNoRows
		}
		return web.Stream(func(w http.ResponseWriter) { serve(w, c.Request) }), nil
	}
	if c.Request.URL.Query().Has("playable") {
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
