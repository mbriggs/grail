package web

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type Attachments struct{ RoomScoped }

func (h ApplicationHelper) AttachmentPath(post chat.Post) string {
	return h.MessagePath(post) + "/attachment?file=" + post.FileID
}

func (c *Attachments) Show(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	query := c.Query
	file := query.Get("file")
	if query.Has("file") && (file == "" || len(query["file"]) != 1) {
		return nil, sql.ErrNoRows
	}
	message := chat.MessageRef{Viewer: c.Viewer, Room: c.roomID, ID: id}
	ref := message.Attachment(file)
	if query.Has("quote") {
		token, err := ref.Quote(ctx, c.DB)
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
