package messages

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type AttachmentsController struct {
	controllers.RoomScopedController
}

func Attachment(scope controllers.RoomScopedController) web.Actions {
	c := AttachmentsController{scope}
	return web.BindActions(c, web.Methods[*AttachmentsController]{Show: web.WithID((*AttachmentsController).Show)})
}

func (c *AttachmentsController) Show(ctx context.Context, id int64) (web.Response, error) {
	query := c.Query
	file := query.Get("file")
	if query.Has("file") && (file == "" || len(query["file"]) != 1) {
		return nil, sql.ErrNoRows
	}
	message := chat.MessageRef{Viewer: c.Viewer, Room: c.RoomID, ID: id}
	ref := message.Attachment(file)
	if query.Has("preview") {
		data, err := ref.Preview(ctx, c.Records())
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
		src, err := ref.Playback(ctx, c.Records())
		if err != nil {
			return nil, err
		}
		return web.Stream(func(w http.ResponseWriter) { storage.ServeMP4(w, c.Request, src) }), nil
	}
	name, src, err := ref.File(ctx, c.Records())
	if err != nil {
		return nil, err
	}
	return web.Stream(func(w http.ResponseWriter) {
		storage.ServeDownload(w, c.Request, name, src)
	}), nil
}
