package web

import (
	"bytes"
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
	name, data, err := ref.File(ctx, c.DB, preview)
	if err != nil {
		return nil, err
	}
	if preview {
		serve := storage.Preview(data)
		if serve == nil {
			return nil, sql.ErrNoRows
		}
		return func(w http.ResponseWriter) error { serve(w, c.Request); return nil }, nil
	}
	return func(w http.ResponseWriter) error {
		storage.ServeDownload(w, c.Request, name, bytes.NewReader(data))
		return nil
	}, nil
}
