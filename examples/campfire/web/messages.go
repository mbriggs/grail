package web

import (
	"context"
	"database/sql"
	"html/template"
	"mime/multipart"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/internal/rendercache"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type editorPrompts struct {
	RoomID   int64
	HasEmoji bool
}

func (ApplicationHelper) Prompts(roomID int64, hasEmoji bool) editorPrompts {
	return editorPrompts{roomID, hasEmoji}
}

type Messages struct {
	RoomScoped
	ref       chat.MessageRef
	format    string
	EditError string
}

type messageInput[F any] struct {
	Body       *string `form:"body"`
	ClientID   string  `form:"client_message_id"`
	Attachment F       `form:"attachment"`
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

var messageCard = web.Fragment[helpers.MessageHelper, chat.Post]{Entry: "messages/_message.html.grail", Revision: "once/message/v1"}
var messageCards = rendercache.New()

func (c *PageController) MessageCards(posts []chat.Post) (template.HTML, error) {
	return messageCard.Collection(c, messageCards, posts, chat.Post.PresentationKey)
}

var messageList = web.View[*Messages, []chat.Post]("messages/index.html.grail")

const missingRoom web.View[*Messages, string] = "messages/unavailable.html.grail"
const missingRoomStream web.View[ApplicationHelper, string] = "messages/unavailable_stream.html.grail"

func messageViews(entries ...web.ViewBinding) *web.ViewSet {
	return loadViews(append(entries, helpers.AppendPost, helpers.ReplacePost, helpers.RemovePost)...)
}

// MessageStreams binds the three room events to one template revision.
type MessageStreams struct {
	Append  chat.AppendPost
	Replace chat.ReplacePost
	Remove  chat.RemovePost
}

// LoadMessageStreams loads the same templates for jobs without a request.
func LoadMessageStreams() MessageStreams {
	snapshot := messageViews().Snapshot()
	return MessageStreams{
		Append:  web.Renderer(snapshot, helpers.AppendPost),
		Replace: web.Renderer(snapshot, helpers.ReplacePost),
		Remove:  web.Renderer(snapshot, helpers.RemovePost),
	}
}

var editMessage = web.Page("messages/edit", (*Messages).editor).InFrame(func(detail chat.MessageDetail) string {
	return helpers.MessageHelper{}.EditMessageFrame(detail.Post.ID)
})

func (c Messages) actions() web.Actions {
	c.Heading = "Message"
	show := web.Page("messages/show", (*Messages).Show)
	c.Views = messageViews(show, editMessage, messageList, messageCard, missingRoom, missingRoomStream)
	return web.BindActions(c, web.Methods[*Messages]{
		Index:   (*Messages).Index,
		Show:    show.Run,
		Edit:    (*Messages).Edit,
		Create:  (*Messages).Create,
		Update:  (*Messages).Update,
		Destroy: (*Messages).Destroy,
	})
}

func (*Messages) Filters() web.Filters[*Messages] {
	return web.Filters[*Messages]{
		{Before: (*Messages).setMessage, Except: []string{"Create", "Index"}},
		{Before: (*Messages).negotiate},
	}
}

func (c *Messages) setMessage(context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	c.ref = chat.MessageRef{Host: c.Request.Host, Viewer: c.Viewer, Room: c.roomID, ID: id}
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
		return web.Head(406), nil
	}
	return nil, nil
}

func (c *Messages) Index(ctx context.Context) (web.Response, error) {
	h := chat.History{Host: c.Request.Host, Room: c.roomID, Viewer: c.UserID}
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
	return web.RenderPrivate(c, messageList, posts), nil
}

func (c *Messages) Show(ctx context.Context) (chat.MessageDetail, error) {
	detail, err := c.ref.Find(ctx, c.DB)
	if err == chat.ErrBody && detail.Post.Unreadable {
		return detail, nil
	}
	return detail, err
}

func (c *Messages) editor(ctx context.Context) (chat.MessageDetail, error) {
	return c.ref.Editor(ctx, c.DB)
}

func (c *Messages) Edit(ctx context.Context) (web.Response, error) {
	return controllers.PermissionResult(editMessage.Run(c, ctx))
}

func authorizeEdit(ctx context.Context, db *sql.DB, ref chat.MessageRef) (web.Response, error) {
	allowed, err := ref.CanEdit(ctx, db)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return web.Head(403), nil
	}
	return nil, nil
}

func (c *Messages) withDraft(ctx context.Context, save controllers.SaveDraft) (web.Response, error) {
	r := c.Request
	input, detach, err := readMessage(r)
	if err != nil || len(input.ClientID) > 128 || input.Body == nil && input.Attachment == nil && !detach {
		return web.Head(400), nil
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
		member, err := chat.Member(ctx, c.DB, c.UserID, c.roomID)
		if err != nil {
			return nil, err
		}
		if !member {
			return c.unavailable(), nil
		}
	}
	return save.WithFile(ctx, draft, part, c.FileLimit)
}

func (c *Messages) Create(ctx context.Context) (web.Response, error) {
	return c.withDraft(ctx, c.publish)
}

func (c *Messages) publish(ctx context.Context, draft chat.Draft) (web.Response, error) {
	draft.Host = c.Request.Host
	payload, err := draft.Publish(ctx, c.DB, c.roomID, c.UserID, web.Renderer(c, helpers.AppendPost))
	if report.IsOnly(err, sql.ErrNoRows) {
		return c.unavailable(), nil
	}
	return c.respond(payload, err, c.Redirect(paths.Room(c.roomID)))
}

func (c *Messages) unavailable() web.Response {
	const notice = "This room was deleted or you no longer have access."
	if c.format == web.TurboStream {
		return web.RenderTurboView(c, missingRoomStream, notice, 404)
	}
	return web.RenderView(c, missingRoom, notice, 404)
}

func (c *Messages) Update(ctx context.Context) (web.Response, error) {
	if halt, err := authorizeEdit(ctx, c.DB, c.ref); err != nil || halt != nil {
		return halt, err
	}
	return c.withDraft(ctx, c.replace)
}

func (c *Messages) replace(ctx context.Context, draft chat.Draft) (web.Response, error) {
	payload, err := c.ref.Update(ctx, c.DB, draft, web.Renderer(c, helpers.ReplacePost))
	if c.format == web.HTML && report.IsOnly(err, chat.ErrBody) {
		detail, err := c.editor(ctx)
		if err != nil {
			return controllers.PermissionResult(nil, err)
		}
		c.EditError = "Enter a valid message."
		detail.Editor = draft.Body
		return editMessage.Render(c, detail, http.StatusUnprocessableEntity), nil
	}
	return c.respond(payload, err, web.RedirectTo(helpers.RoomMessages(c.roomID).Show(c.ref.ID), 302))
}

func (c *Messages) Destroy(ctx context.Context) (web.Response, error) {
	payload, err := c.ref.Destroy(ctx, c.DB, web.Renderer(c, helpers.RemovePost))
	return c.respond(payload, err, c.Redirect(paths.Room(c.roomID)))
}

func (c *Messages) respond(payload []byte, err error, html web.Response) (web.Response, error) {
	if report.IsOnly(err, chat.ErrBody) {
		return web.Head(422), nil
	}
	if err != nil || c.format == web.HTML {
		return controllers.PermissionResult(html, err)
	}
	return web.RenderTurboStream(payload, http.StatusOK), nil
}
