// Package messages handles room messages, attachments, link previews and boosts.
package messages

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"mime/multipart"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
)

type MessagesController struct {
	helpers.MessageHelper
	format    string
	EditError string
	controllers.RoomScopedController
	ref       chat.MessageRef
	FileLimit chat.AttachmentLimit
}

type messageInput[F any] struct {
	Attachment F       `form:"attachment"`
	Body       *string `form:"body"`
	ClientID   string  `form:"client_message_id"`
}

var messageFields = params.Tagged[messageInput[*multipart.FileHeader]]("message").Must()
var messageTextFields = params.Tagged[messageInput[*string]]("message").Must()

// An empty URL-encoded attachment clears the file on update. An unselected
// multipart picker leaves it alone, even when editing the caption.
func readMessage(r *http.Request) (messageInput[*multipart.FileHeader], bool, error) {
	if r.Method != http.MethodPost && r.MultipartForm == nil {
		edit, err := web.Permitted(r, messageTextFields)
		if edit.Attachment != nil && *edit.Attachment != "" {
			err = chat.ErrBody
		}
		return messageInput[*multipart.FileHeader]{Body: edit.Body, ClientID: edit.ClientID}, edit.Attachment != nil, err
	}
	input, err := web.Permitted(r, messageFields)
	return input, false, err
}

var messageList = web.View[*MessagesController, []chat.Post]("messages/index.html.grail")

const missingRoom web.View[*MessagesController, string] = "messages/unavailable.html.grail"
const missingRoomStream web.View[helpers.MessageHelper, string] = "messages/unavailable_stream.html.grail"

var editMessage = web.Page("messages/edit", (*MessagesController).editor).InFrame(func(detail chat.MessageDetail) string {
	return helpers.MessageHelper{}.EditMessageFrame(detail.Post.ID)
})

func Posts(scope controllers.RoomScopedController, limit chat.AttachmentLimit) web.Actions {
	c := MessagesController{RoomScopedController: scope, FileLimit: limit}
	c.Heading = "Message"
	show := web.Page("messages/show", (*MessagesController).Show)
	c.LoadViews(show, editMessage, messageList, helpers.MessageCard, missingRoom, missingRoomStream, helpers.AppendPost, helpers.ReplacePost, helpers.RemovePost)
	return web.BindActions(c, web.Methods[*MessagesController]{
		Index:   (*MessagesController).Index,
		Show:    show.Run,
		Edit:    (*MessagesController).Edit,
		Create:  (*MessagesController).Create,
		Update:  (*MessagesController).Update,
		Destroy: (*MessagesController).Destroy,
	})
}

func (*MessagesController) Filters() web.Filters[*MessagesController] {
	return web.Filters[*MessagesController]{
		{Before: (*MessagesController).setMessage, Except: []string{"Create", "Index"}},
		{Before: (*MessagesController).negotiate},
	}
}

func (c *MessagesController) setMessage(context.Context) (web.Response, error) {
	id, err := web.PathID(c.Request, "id")
	c.ref = chat.MessageRef{Host: c.Request.Host, Viewer: c.Viewer, Room: c.RoomID, ID: id}
	return nil, err
}

func (c *MessagesController) negotiate(context.Context) (web.Response, error) {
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
		return web.Head(406), nil
	}
	return nil, nil
}

func (c *MessagesController) Index(ctx context.Context) (web.Response, error) {
	h := chat.History{Host: c.Request.Host, Room: c.RoomID, Viewer: c.UserID}
	if !controllers.HistoryCursor(c.Query, &h) {
		return web.Head(400), nil
	}
	posts, err := h.Page(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	if len(posts) == 0 {
		return web.Head(204), nil
	}
	body, err := messageList.Render(c, c, posts)
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error {
		web.ServePrivate(w, c.Request, "text/html; charset=utf-8", []byte(body))
		return nil
	}, nil
}

func (c *MessagesController) Show(ctx context.Context) (chat.MessageDetail, error) {
	return c.ref.Card(ctx, c.DB)
}

func (c *MessagesController) editor(ctx context.Context) (chat.MessageDetail, error) {
	return c.ref.Editor(ctx, c.DB)
}

func (c *MessagesController) Edit(ctx context.Context) (web.Response, error) {
	return controllers.PermissionResult(editMessage.Run(c, ctx))
}

func authorizeEdit(ctx context.Context, db *sql.DB, ref chat.MessageRef) (web.Response, error) {
	allowed, err := ref.CanEdit(ctx, sqlite.Wrap(db))
	if err != nil {
		return nil, err
	}
	if !allowed {
		return web.Head(403), nil
	}
	return nil, nil
}

func emptyMessage(input messageInput[*multipart.FileHeader]) bool {
	return input.Body == nil && input.Attachment == nil
}

func (c *MessagesController) withDraft(ctx context.Context, save controllers.SaveDraft) (web.Response, error) {
	r := c.Request
	input, detach, err := readMessage(r)
	if err != nil || len(input.ClientID) > 128 || emptyMessage(input) && !detach {
		return web.InvalidInput(err)
	}
	draft := chat.Draft{ClientMessageID: input.ClientID, Detach: detach}
	if input.Body != nil {
		if len(*input.Body) > chat.MaxMessageBody {
			return web.Head(400), nil
		}
		draft.Body = *input.Body
		draft.ClearCaption = *input.Body == ""
	}
	if r.MultipartForm == nil || len(r.MultipartForm.File) == 0 {
		return save(ctx, draft)
	}
	part := input.Attachment
	if len(r.MultipartForm.File) != 1 || part == nil {
		return web.Head(400), nil
	}
	if r.Method == http.MethodPost {
		member, err := chat.Member(ctx, c.Records(), c.UserID, c.RoomID)
		if err != nil {
			return nil, err
		}
		if !member {
			return c.unavailable()
		}
	}
	return save.WithFile(ctx, draft, part, c.FileLimit)
}

func (c *MessagesController) Create(ctx context.Context) (web.Response, error) {
	return c.withDraft(ctx, c.publish)
}

func (c *MessagesController) publish(ctx context.Context, draft chat.Draft) (web.Response, error) {
	draft.Host = c.Request.Host
	payload, err := draft.Publish(ctx, c.DB, c.RoomID, c.UserID, web.Renderer(c, helpers.AppendPost))
	if errors.Is(err, sql.ErrNoRows) {
		return c.unavailable()
	}
	return c.respond(payload, err, c.Redirect(paths.Room(c.RoomID)))
}

func (c *MessagesController) unavailable() (web.Response, error) {
	const notice = "This room was deleted or you no longer have access."
	if c.format == web.TurboStream {
		body, err := web.Renderer(c, missingRoomStream)(notice)
		if err != nil {
			return nil, err
		}
		return web.RenderTurboStream(body, 404), nil
	}
	return web.RenderView(c, missingRoom, notice, 404), nil
}

func (c *MessagesController) Update(ctx context.Context) (web.Response, error) {
	if halt, err := authorizeEdit(ctx, c.DB, c.ref); err != nil || halt != nil {
		return halt, err
	}
	return c.withDraft(ctx, c.replace)
}

func (c *MessagesController) replace(ctx context.Context, draft chat.Draft) (web.Response, error) {
	payload, err := c.ref.Update(ctx, c.DB, draft, web.Renderer(c, helpers.ReplacePost))
	if c.format == web.HTML && errors.Is(err, chat.ErrBody) {
		detail, editorErr := c.editor(ctx)
		if editorErr != nil {
			return controllers.PermissionResult(nil, editorErr)
		}
		c.EditError = "Enter a valid message."
		detail.Editor = draft.Body
		return editMessage.Render(c, detail, http.StatusUnprocessableEntity), nil
	}
	return c.respond(payload, err, c.Redirect(helpers.RoomMessages(c.RoomID).Show(c.ref.ID), 302))
}

func (c *MessagesController) Destroy(ctx context.Context) (web.Response, error) {
	payload, err := c.ref.Destroy(ctx, c.DB, web.Renderer(c, helpers.RemovePost))
	return c.respond(payload, err, c.Redirect(paths.Room(c.RoomID)))
}

func (c *MessagesController) respond(payload []byte, err error, html web.Response) (web.Response, error) {
	if errors.Is(err, chat.ErrBody) {
		return web.Head(422), nil
	}
	if err != nil || c.format == web.HTML {
		return controllers.PermissionResult(html, err)
	}
	return web.RenderTurboStream(payload, http.StatusOK), nil
}

func (c *MessagesController) MessageCards(posts []chat.Post) (template.HTML, error) {
	return helpers.RenderCards(c, helpers.MessageCard, posts)
}
