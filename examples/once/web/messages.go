package web

import (
	"context"
	"database/sql"
	"errors"
	"mime/multipart"
	"net/http"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type Messages struct {
	ApplicationController
	ref        domain.MessageRef
	format     string
	detail     domain.MessageDetail
	draft      domain.Draft
	attachment *multipart.FileHeader
}

type messageInput struct {
	Body       *string               `db:"body"`
	ClientID   string                `db:"client_message_id"`
	Attachment *multipart.FileHeader `db:"attachment"`
}

var messageFields = params.Permit(
	model.Field[messageInput, string]("body"),
	model.Field[messageInput, string]("client_message_id"),
	model.Field[messageInput, *multipart.FileHeader]("attachment"),
).WithRoot("message").Must()
var messageList = web.View[ApplicationHelper, []domain.Post]("messages/index.html.grail")
var appendPost = web.View[ApplicationHelper, domain.Post]("messages/create.html.grail")
var replacePost = web.View[ApplicationHelper, domain.Post]("messages/update.html.grail")
var removePost = web.View[ApplicationHelper, domain.Post]("messages/destroy.html.grail")

func (c Messages) actions() web.Actions {
	c.Heading, c.Paths = "Message", "/rooms"
	show := web.Page("messages/show", (*Messages).Show)
	edit := web.Page("messages/edit", (*Messages).Show)
	c.Views = loadViews(show, edit, messageList, appendPost, replacePost, removePost)
	return web.BindActions(c, web.Methods[*Messages]{
		Index:   (*Messages).Index,
		Show:    show.Run,
		Edit:    edit.Run,
		Create:  (*Messages).Create,
		Update:  (*Messages).Update,
		Destroy: (*Messages).Destroy,
	})
}

func (*Messages) Filters() web.Filters[*Messages] {
	return web.Filters[*Messages]{
		{Before: (*Messages).setRoom},
		{Before: (*Messages).setMessage, Except: []string{"Create", "Index"}},
		{Before: (*Messages).negotiate},
		{Before: (*Messages).input, Only: []string{"Create", "Update"}},
		{Around: (*Messages).openAttachment, Only: []string{"Create", "Update"}},
		{Before: (*Messages).load, Only: []string{"Show", "Edit"}},
		{Before: (*Messages).ensureCanAdminister, Only: []string{"Edit"}},
	}
}

func (c *Messages) setRoom(context.Context) (web.Response, error) {
	room, err := web.PathID(c.Request, "room")
	c.ref = domain.MessageRef{Host: c.Request.Host, Viewer: c.UserID, Room: room}
	return nil, err
}

func (c *Messages) setMessage(context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	c.ref.ID = id
	return nil, err
}

func (c *Messages) negotiate(context.Context) (web.Response, error) {
	offers := []string{web.HTML, web.TurboStream}
	switch c.Request.Method {
	case "GET", "HEAD":
		// A redirected Turbo submission still prefers streams on the GET.
		offers = offers[:1]
	case "PATCH", "PUT":
		// The editor needs the whole frame. The presentation target
		// exists only in browsers that aren't editing the message.
		c.Header().Add("Vary", "Turbo-Frame")
		if c.Request.Header.Get("Turbo-Frame") != "" {
			offers = offers[:1]
		}
	}
	c.format = c.Negotiate(offers...)
	if c.format == "" {
		return status(406), nil
	}
	return nil, nil
}

func (c *Messages) Index(ctx context.Context) (web.Response, error) {
	h := domain.History{Host: c.Request.Host, Room: c.ref.Room, Viewer: c.UserID}
	if !historyCursor(c.Request, &h) {
		return status(400), nil
	}
	posts, err := h.Page(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	if len(posts) == 0 {
		return status(204), nil
	}
	html, err := messageList.Render(c.ViewSnapshot(), c.ApplicationHelper, posts)
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error {
		web.ServePrivate(w, c.Request, "text/html; charset=utf-8", []byte(html))
		return nil
	}, nil
}

func (c *Messages) load(ctx context.Context) (web.Response, error) {
	detail, err := c.ref.Find(ctx, c.DB)
	c.detail = detail
	return nil, err
}

func (c *Messages) ensureCanAdminister(context.Context) (web.Response, error) {
	if !c.detail.CanAdminister {
		return status(403), nil
	}
	return nil, nil
}

func (c *Messages) Show(context.Context) (domain.MessageDetail, error) {
	return c.detail, nil
}

func (c *Messages) MessagePath() string {
	return c.Paths.Nested(c.ref.Room, "messages").Show(c.ref.ID)
}

func (c *Messages) input(ctx context.Context) (web.Response, error) {
	r := c.Request
	input, err := web.Permitted(r, messageFields)
	if err != nil || len(input.ClientID) > 128 || input.Body == nil && input.Attachment == nil {
		return status(400), nil
	}
	c.draft.ClientMessageID = input.ClientID
	if input.Body != nil {
		if len(*input.Body) > 64<<10 {
			return status(400), nil
		}
		c.draft.Body = *input.Body
		c.draft.ClearCaption = *input.Body == ""
	}
	if r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		part := input.Attachment
		if len(r.MultipartForm.File) != 1 || part == nil || c.FileLimit > 0 && part.Size > int64(c.FileLimit) {
			return status(400), nil
		}
		// Avoid decoding an outsider's upload. Writes recheck under the
		// writer lock in case membership changes during processing.
		member, err := domain.Member(ctx, c.DB, c.UserID, c.ref.Room)
		if err != nil {
			return nil, err
		}
		if !member {
			return nil, sql.ErrNoRows
		}
		c.draft.Limit = int64(c.FileLimit)
		c.attachment = part
	}
	return nil, nil
}

func (c *Messages) openAttachment(_ context.Context, next func() error) error {
	if c.attachment != nil {
		file, err := storage.OpenUpload(c.attachment)
		if err != nil {
			return err
		}
		defer file.Close()
		c.draft.File = file
	}
	return next()
}

func (c *Messages) Create(ctx context.Context) (web.Response, error) {
	render := appendPost.Renderer(c.ViewSnapshot(), c.ApplicationHelper)
	payload, err := c.draft.Publish(ctx, c.DB, c.ref.Room, c.UserID, render)
	return c.respond(payload, err, c.Redirect(c.Paths.Show(c.ref.Room)))
}

func (c *Messages) Update(ctx context.Context) (web.Response, error) {
	render := replacePost.Renderer(c.ViewSnapshot(), c.ApplicationHelper)
	payload, err := c.ref.Update(ctx, c.DB, c.draft, render)
	return c.respond(payload, err, c.found(c.MessagePath()))
}

func (c *Messages) Destroy(ctx context.Context) (web.Response, error) {
	render := removePost.Renderer(c.ViewSnapshot(), c.ApplicationHelper)
	payload, err := c.ref.Destroy(ctx, c.DB, render)
	return c.respond(payload, err, c.Redirect(c.Paths.Show(c.ref.Room)))
}

func (c *Messages) respond(payload []byte, err error, html web.Response) (web.Response, error) {
	if report.Single(err) && errors.Is(err, domain.ErrBody) {
		return status(422), nil
	}
	if report.Single(err) && errors.Is(err, domain.ErrForbidden) {
		return status(403), nil
	}
	if err != nil {
		return nil, err
	}
	if c.format == web.HTML {
		return html, nil
	}
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", web.TurboStream+"; charset=utf-8")
		_, err := w.Write(payload)
		return err
	}, nil
}

// RenderRemoval shares the controller's Turbo Stream template with the worker.
func RenderRemoval() func(domain.Post) ([]byte, error) {
	return removePost.Renderer(loadViews(removePost).Snapshot(), ApplicationHelper{})
}

// RenderUpdate shares the replacement stream with the video worker.
func RenderUpdate() func(domain.Post) ([]byte, error) {
	return replacePost.Renderer(loadViews(replacePost).Snapshot(), ApplicationHelper{})
}

func historyCursor(r *http.Request, h *domain.History) bool {
	q := r.URL.Query()
	selected := false
	for name, dest := range map[string]*int64{"before": &h.Before, "after": &h.After, "around": &h.Around} {
		if q.Has(name) {
			id, err := params.Scalar[int64](q[name])
			if err != nil || id <= 0 || selected {
				return false
			}
			*dest = id
			selected = true
		}
	}
	return true
}

// RenderCreation shares the room's append template with webhook replies.
func RenderCreation() func(domain.Post) ([]byte, error) {
	return appendPost.Renderer(loadViews(appendPost).Snapshot(), ApplicationHelper{})
}
