package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Messages struct {
	ApplicationController
	ref    domain.MessageRef
	format string
	detail domain.MessageDetail
}

var messageFields = params.Permit(domain.Messages.Body, domain.Messages.ClientMessageID).Must()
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
		{Before: (*Messages).load, Only: []string{"Show", "Edit"}},
		{Before: (*Messages).ensureCanAdminister, Only: []string{"Edit"}},
	}
}

func (c *Messages) setRoom(context.Context) (web.Response, error) {
	room, err := web.PathID(c.Request, "room")
	c.ref = domain.MessageRef{Viewer: c.UserID, Room: room}
	return nil, err
}

func (c *Messages) setMessage(context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	c.ref.ID = id
	return nil, err
}

func (c *Messages) negotiate(context.Context) (web.Response, error) {
	c.Header().Add("Vary", "Accept")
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
	c.format = web.Negotiate(c.Request, offers...)
	if c.format == "" {
		return status(406), nil
	}
	return nil, nil
}

func (c *Messages) Index(ctx context.Context) (web.Response, error) {
	h := domain.History{Room: c.ref.Room, Viewer: c.UserID}
	q := c.Request.URL.Query()
	selected := false
	for name, dest := range map[string]*int64{"before": &h.Before, "after": &h.After, "around": &h.Around} {
		if q.Has(name) {
			id, err := params.Scalar[int64](q[name])
			if err != nil || id <= 0 || selected {
				return status(400), nil
			}
			*dest = id
			selected = true
		}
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
	return web.Paths(c.Paths.Show(c.ref.Room) + "/messages").Show(c.ref.ID)
}

func (c *Messages) input() (string, string, int) {
	r := c.Request
	if r.MultipartForm != nil && len(r.MultipartForm.File) > 0 || !messageFields.Supplied(r.PostForm, domain.Messages.Body) {
		return "", "", 400
	}
	input, err := web.Permitted(r, messageFields)
	if err != nil || len(input.Body) > 64<<10 || len(input.ClientMessageID) > 128 {
		return "", "", 400
	}
	return input.Body, input.ClientMessageID, 0
}

func (c *Messages) Create(ctx context.Context) (web.Response, error) {
	body, clientID, code := c.input()
	if code != 0 {
		return status(code), nil
	}
	payload, err := domain.Publish(ctx, c.DB, c.ref.Room, c.UserID, body, clientID, c.render(appendPost))
	return c.respond(payload, err, c.Redirect(c.Paths.Show(c.ref.Room)))
}

func (c *Messages) Update(ctx context.Context) (web.Response, error) {
	body, _, code := c.input()
	if code != 0 {
		return status(code), nil
	}
	payload, err := c.ref.Update(ctx, c.DB, body, c.render(replacePost))
	return c.respond(payload, err, c.found(c.MessagePath()))
}

func (c *Messages) Destroy(ctx context.Context) (web.Response, error) {
	payload, err := c.ref.Destroy(ctx, c.DB, c.render(removePost))
	return c.respond(payload, err, c.Redirect(c.Paths.Show(c.ref.Room)))
}

func (c *Messages) render(entry web.View[ApplicationHelper, domain.Post]) func(domain.Post) ([]byte, error) {
	return postRenderer(c.ViewSnapshot(), entry)
}

func postRenderer(snapshot *web.ViewSnapshot, entry web.View[ApplicationHelper, domain.Post]) func(domain.Post) ([]byte, error) {
	return func(post domain.Post) ([]byte, error) {
		html, err := entry.Render(snapshot, ApplicationHelper{}, post)
		return []byte(html), err
	}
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
	return postRenderer(loadViews(removePost).Snapshot(), removePost)
}
