package web

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/web"
)

type Messages struct{ ApplicationController }

var appendPost = web.View[ApplicationHelper, domain.Post]("messages/create.html.grail")

func status(code int) web.Response {
	return func(w http.ResponseWriter) error { w.WriteHeader(code); return nil }
}

func (c *Messages) Create(ctx context.Context) (web.Response, error) {
	c.Header().Add("Vary", "Accept")
	format := web.Negotiate(c.Request, web.HTML, web.TurboStream)
	if format == "" {
		return status(406), nil
	}
	room, err := strconv.ParseInt(c.Request.PathValue("room"), 10, 64)
	if err != nil || room < 1 {
		return nil, sql.ErrNoRows
	}
	fields := c.Request.PostForm
	source, err := params.Scalar[string](fields["message[body]"])
	if err != nil || len(source) > 64<<10 || c.Request.MultipartForm != nil && len(c.Request.MultipartForm.File) > 0 {
		return status(400), nil
	}
	var clientID string
	if v, ok := fields["message[client_message_id]"]; ok {
		clientID, err = params.Scalar[string](v)
		if err != nil || len(clientID) > 128 {
			return status(400), nil
		}
	}
	body, err := richtext.Parse(source)
	if err != nil || strings.TrimSpace(body.Text) == "" {
		return status(422), nil
	}
	payload, err := domain.Publish(ctx, c.DB, room, c.UserID, body, clientID, func(post domain.Post) ([]byte, error) {
		rendered, err := appendPost.Render(c.ViewSnapshot(), c.ApplicationHelper, post)
		return []byte(rendered), err
	})
	if err != nil {
		return nil, err
	}
	if format == web.HTML {
		return c.Redirect(c.Paths.Show(room)), nil
	}
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", web.TurboStream+"; charset=utf-8")
		_, err := w.Write(payload)
		return err
	}, nil
}
