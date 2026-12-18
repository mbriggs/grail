package web

import (
	"context"
	"database/sql"
	"html/template"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type Messages struct {
	RoomScoped
	ref       chat.MessageRef
	format    string
	detail    chat.MessageDetail
	EditError string
}

const maxMessageBody = 64 << 10

// Reserve space for multipart framing. Only browser uploads carry a caption.
func messageFormLimit(limit chat.AttachmentLimit, caption int64) int64 {
	if limit == 0 {
		return math.MaxInt64
	}
	return int64(limit) + caption + (64 << 10)
}

type messageInput struct {
	Body       *string               `form:"body"`
	ClientID   string                `form:"client_message_id"`
	Attachment *multipart.FileHeader `form:"attachment"`
}

var messageFields = params.Tagged[messageInput]("message").Must()

var messageCard = web.Fragment[ApplicationHelper, chat.Post]{Entry: "messages/_message.html.grail", Revision: "once/message/v1"}
var messageCards = cache.NewMemory[template.HTML](32 << 20)

func (c *ApplicationController) MessageCards(posts []chat.Post) (template.HTML, error) {
	return messageCard.Collection(c.ViewSnapshot(), messageCards, posts, chat.Post.PresentationKey)
}

var messageList = web.View[*Messages, []chat.Post]("messages/index.html.grail")

const missingRoom web.View[*Messages, string] = "messages/unavailable.html.grail"
const missingRoomStream web.View[ApplicationHelper, string] = "messages/unavailable_stream.html.grail"

var appendPost = web.View[ApplicationHelper, chat.Post]("messages/create.html.grail")
var replacePost = web.View[ApplicationHelper, chat.Post]("messages/update.html.grail")
var removePost = web.View[ApplicationHelper, chat.Post]("messages/destroy.html.grail")

// MessageStreams binds the three room events to one template revision.
type MessageStreams struct {
	Append  chat.AppendPost
	Replace chat.ReplacePost
	Remove  chat.RemovePost
}

// LoadMessageStreams loads the same templates for jobs without a request.
func LoadMessageStreams() MessageStreams {
	return messageStreams(loadViews(appendPost, replacePost, removePost).Snapshot())
}

func messageStreams(snapshot *web.ViewSnapshot) MessageStreams {
	return MessageStreams{
		Append:  appendPost.Renderer(snapshot, ApplicationHelper{}),
		Replace: replacePost.Renderer(snapshot, ApplicationHelper{}),
		Remove:  removePost.Renderer(snapshot, ApplicationHelper{}),
	}
}

var editMessage = web.Page("messages/edit", (*Messages).Edit).InFrame(func(detail chat.MessageDetail) string {
	return "edit_message_" + strconv.FormatInt(detail.Post.ID, 10)
})

func (c Messages) actions() web.Actions {
	c.Heading, c.Paths = "Message", "/rooms"
	show := web.Page("messages/show", (*Messages).Show)
	c.Views = loadViews(show, editMessage, messageList, messageCard, appendPost, replacePost, removePost, missingRoom, missingRoomStream)
	return web.BindActions(c, web.Methods[*Messages]{
		Index:   (*Messages).Index,
		Show:    show.Run,
		Edit:    editMessage.Run,
		Create:  (*Messages).Create,
		Update:  (*Messages).Update,
		Destroy: (*Messages).Destroy,
	})
}

func (*Messages) Filters() web.Filters[*Messages] {
	return web.Filters[*Messages]{
		{Before: (*Messages).setMessage, Except: []string{"Create", "Index"}},
		{Before: (*Messages).negotiate},
		{Before: (*Messages).loadEditor, Only: []string{"Edit"}},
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
	if !historyCursor(c.Query, &h) {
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
	return c.ref.Find(ctx, c.DB)
}

func (c *Messages) loadEditor(ctx context.Context) (web.Response, error) {
	detail, err := c.Show(ctx)
	if err != nil {
		return nil, err
	}
	if !detail.CanAdminister {
		return web.Head(403), nil
	}
	c.detail = detail
	return nil, nil
}

func (c *Messages) Edit(context.Context) (chat.MessageDetail, error) {
	return c.detail, nil
}

func roomMessages(room int64) web.Paths {
	return web.Paths("/rooms").Nested(room, "messages")
}

func (ApplicationHelper) AuthorTitle(post chat.Post) string {
	if strings.TrimSpace(post.AuthorBio) == "" {
		return post.Author
	}
	return post.Author + " – " + post.AuthorBio
}

func (ApplicationHelper) Permalink(post chat.Post) string {
	return web.Paths("/rooms").Show(post.RoomID) + "/@" + strconv.FormatInt(post.ID, 10)
}

func (ApplicationHelper) MessagePath(post chat.Post) string {
	return roomMessages(post.RoomID).Show(post.ID)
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

type saveDraft func(context.Context, chat.Draft) (web.Response, error)

func (save saveDraft) withFile(ctx context.Context, draft chat.Draft, part *multipart.FileHeader, limit chat.AttachmentLimit) (web.Response, error) {
	if limit > 0 && part.Size > int64(limit) {
		return attachmentTooLarge(limit), nil
	}
	file, err := storage.OpenUpload(part)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	draft.File = file
	draft.Limit = int64(limit)
	return save(ctx, draft)
}

func (c *Messages) withDraft(ctx context.Context, save saveDraft) (web.Response, error) {
	r := c.Request
	input, err := web.Permitted(r, messageFields)
	if err != nil || len(input.ClientID) > 128 || input.Body == nil && input.Attachment == nil {
		return web.Head(400), nil
	}
	draft := chat.Draft{ClientMessageID: input.ClientID}
	if input.Body != nil {
		if len(*input.Body) > maxMessageBody {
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
	return save.withFile(ctx, draft, part, c.FileLimit)
}

func attachmentTooLarge(limit chat.AttachmentLimit) web.Response {
	return web.RenderText("Attachment is larger than "+limit.ErrorLabel(), 422)
}

func (c *Messages) Create(ctx context.Context) (web.Response, error) {
	return c.withDraft(ctx, c.publish)
}

func (c *Messages) publish(ctx context.Context, draft chat.Draft) (web.Response, error) {
	render := messageStreams(c.ViewSnapshot()).Append
	payload, err := draft.Publish(ctx, c.DB, c.roomID, c.UserID, render)
	if report.IsOnly(err, sql.ErrNoRows) {
		return c.unavailable(), nil
	}
	return c.respond(payload, err, c.Redirect(c.Paths.Show(c.roomID)))
}

func (c *Messages) unavailable() web.Response {
	const notice = "This room was deleted or you no longer have access."
	if c.format == web.TurboStream {
		return c.streamError(missingRoomStream, notice, 404)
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
	render := messageStreams(c.ViewSnapshot()).Replace
	payload, err := c.ref.Update(ctx, c.DB, draft, render)
	if c.format == web.HTML && report.IsOnly(err, chat.ErrBody) {
		if halt, err := c.loadEditor(ctx); err != nil || halt != nil {
			return halt, err
		}
		c.EditError = "Enter a valid message."
		c.detail.Editor = draft.Body
		return editMessage.Render(c, c.detail, http.StatusUnprocessableEntity), nil
	}
	return c.respond(payload, err, web.RedirectTo(roomMessages(c.roomID).Show(c.ref.ID), 302))
}

func (c *Messages) Destroy(ctx context.Context) (web.Response, error) {
	render := messageStreams(c.ViewSnapshot()).Remove
	payload, err := c.ref.Destroy(ctx, c.DB, render)
	return c.respond(payload, err, c.Redirect(c.Paths.Show(c.roomID)))
}

func (c *Messages) respond(payload []byte, err error, html web.Response) (web.Response, error) {
	if report.IsOnly(err, chat.ErrBody) {
		return web.Head(422), nil
	}
	if report.IsOnly(err, accounts.ErrForbidden) {
		return web.Head(403), nil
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

func historyCursor(q url.Values, h *chat.History) bool {
	if q.Has("around") {
		value, err := params.Scalar[string](q["around"])
		if err != nil || q.Has("before") || q.Has("after") {
			return false
		}
		for token := range strings.SplitSeq(value, ",") {
			id, err := strconv.ParseInt(token, 10, 64)
			if err != nil || id <= 0 || len(h.Around) >= 40 {
				return false
			}
			h.Around = append(h.Around, id)
		}
		return true
	}
	selected := false
	for name, dest := range map[string]*int64{"before": &h.Before, "after": &h.After} {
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
