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

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/internal/rendercache"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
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

// Reserve space for multipart framing. Only browser uploads carry a caption.
func messageFormLimit(limit chat.AttachmentLimit, caption int64) int64 {
	if limit == 0 {
		return math.MaxInt64
	}
	return int64(limit) + caption + (64 << 10)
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

var messageCard = web.Fragment[ApplicationHelper, chat.Post]{Entry: "messages/_message.html.grail", Revision: "once/message/v1"}
var messageCards = rendercache.New()

func (c *ApplicationController) MessageCards(posts []chat.Post) (template.HTML, error) {
	return messageCard.Collection(c.ViewSnapshot(), messageCards, posts, chat.Post.PresentationKey)
}

var messageList = web.View[*Messages, []chat.Post]("messages/index.html.grail")

const missingRoom web.View[*Messages, string] = "messages/unavailable.html.grail"
const missingRoomStream web.View[ApplicationHelper, string] = "messages/unavailable_stream.html.grail"

var appendPost = web.View[ApplicationHelper, chat.Post]("messages/create.html.grail")
var replacePost = web.View[ApplicationHelper, chat.Post]("messages/update.html.grail")
var removePost = web.View[ApplicationHelper, int64]("messages/destroy.html.grail")

func messageViews(entries ...web.ViewBinding) *web.ViewSet {
	return loadViews(append(entries, appendPost, replacePost, removePost)...)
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
		Append:  web.Renderer(snapshot, appendPost),
		Replace: web.Renderer(snapshot, replacePost),
		Remove:  web.Renderer(snapshot, removePost),
	}
}

func (ApplicationHelper) EditMessageFrame(id int64) string {
	return "edit_message_" + strconv.FormatInt(id, 10)
}

var editMessage = web.Page("messages/edit", (*Messages).editor).InFrame(func(detail chat.MessageDetail) string {
	return ApplicationHelper{}.EditMessageFrame(detail.Post.ID)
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
	return permissionResult(editMessage.Run(c, ctx))
}

func (ApplicationHelper) UserTitle(name, bio string) string {
	return accounts.UserTitle(name, bio)
}

func (ApplicationHelper) Permalink(post chat.Post) string {
	return paths.AtMessage(post.RoomID, post.ID)
}

func (ApplicationHelper) MessagePath(post chat.Post) string {
	return roomMessages(post.RoomID).Show(post.ID)
}

func (ApplicationHelper) EditMessagePath(post chat.Post) string {
	return roomMessages(post.RoomID).Edit(post.ID)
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
	return save.withFile(ctx, draft, part, c.FileLimit)
}

func attachmentTooLarge(limit chat.AttachmentLimit) web.Response {
	return web.RenderText("Attachment is larger than "+limit.ErrorLabel(), 422)
}

func (c *Messages) Create(ctx context.Context) (web.Response, error) {
	return c.withDraft(ctx, c.publish)
}

func (c *Messages) publish(ctx context.Context, draft chat.Draft) (web.Response, error) {
	draft.Host = c.Request.Host
	payload, err := draft.Publish(ctx, c.DB, c.roomID, c.UserID, web.Renderer(c.ViewSnapshot(), appendPost))
	if report.IsOnly(err, sql.ErrNoRows) {
		return c.unavailable(), nil
	}
	return c.respond(payload, err, c.Redirect(roomCollection.Show(c.roomID)))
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
	payload, err := c.ref.Update(ctx, c.DB, draft, web.Renderer(c.ViewSnapshot(), replacePost))
	if c.format == web.HTML && report.IsOnly(err, chat.ErrBody) {
		detail, err := c.editor(ctx)
		if err != nil {
			return permissionResult(nil, err)
		}
		c.EditError = "Enter a valid message."
		detail.Editor = draft.Body
		return editMessage.Render(c, detail, http.StatusUnprocessableEntity), nil
	}
	return c.respond(payload, err, web.RedirectTo(roomMessages(c.roomID).Show(c.ref.ID), 302))
}

func (c *Messages) Destroy(ctx context.Context) (web.Response, error) {
	payload, err := c.ref.Destroy(ctx, c.DB, web.Renderer(c.ViewSnapshot(), removePost))
	return c.respond(payload, err, c.Redirect(roomCollection.Show(c.roomID)))
}

func (c *Messages) respond(payload []byte, err error, html web.Response) (web.Response, error) {
	if report.IsOnly(err, chat.ErrBody) {
		return web.Head(422), nil
	}
	if err != nil || c.format == web.HTML {
		return permissionResult(html, err)
	}
	return web.RenderTurboStream(payload, http.StatusOK), nil
}

func historyCursor(q url.Values, h *chat.History) bool {
	if q.Has("around") {
		value, err := params.Scalar[string](q["around"])
		if err != nil || q.Has("before") || q.Has("after") {
			return false
		}
		for token := range strings.SplitSeq(value, ",") {
			id, err := strconv.ParseInt(token, 10, 64)
			if err != nil || id <= 0 || len(h.Around) >= chat.HistoryPageSize {
				return false
			}
			h.Around = append(h.Around, id)
		}
		return true
	}
	if q.Has("before") {
		id, err := params.Scalar[int64](q["before"])
		h.Before = id
		return err == nil && id > 0 && !q.Has("after")
	}
	if q.Has("after") {
		id, err := params.Scalar[int64](q["after"])
		h.After = id
		return err == nil && id > 0
	}
	return true
}
