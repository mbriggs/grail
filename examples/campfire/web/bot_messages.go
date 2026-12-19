package web

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

// BotAccess never restores a browser session. Only the explicitly routed
// bot actions accept credentials outside the browser CSRF boundary.
type BotAccess struct {
	web.Controller
	DB       *sql.DB
	total    int64
	actor    int64
	canEdit  bool
	byHeader bool
	target   chat.BotMessage
}

func headerKey(r *http.Request) string {
	scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	switch {
	case strings.EqualFold(scheme, "Bearer"):
		return strings.TrimSpace(value)
	case strings.EqualFold(scheme, "Token"):
		token, _, _ := strings.Cut(value, ",")
		return strings.Trim(strings.TrimPrefix(strings.TrimSpace(token), "token="), `"`)
	}
	return ""
}

func (c *BotAccess) authorize(ctx context.Context, db sqlite.DB) (web.Response, error) {
	c.Header().Set("Cache-Control", "no-store")
	c.Header().Set("Referrer-Policy", "no-referrer")
	room, err := web.PathID(c.Request, "room")
	if err != nil {
		return nil, err
	}
	for i, key := range []string{headerKey(c.Request), c.Request.PathValue("bot_key")} {
		if key == "" || key == "bot" {
			continue
		}
		id, err := accounts.AuthenticateBot(ctx, db, key)
		if err == accounts.ErrUnauthorized {
			continue
		}
		if err != nil {
			return nil, err
		}
		c.byHeader, c.actor = i == 0, id
		c.target = chat.BotMessage{Room: room, Host: c.Request.Host, Key: key}
		return nil, c.lookup(ctx, db)
	}
	return c.Redirect(paths.SignIn), nil
}

// Resolve the room or its message before reading the body. Writes recheck
// under the writer lock. Boosting requires visibility, editing requires ownership.
func (c *BotAccess) lookup(ctx context.Context, db sqlite.DB) error {
	if c.Request.PathValue("message") == "" {
		room, err := chat.RoomFor(ctx, db, c.actor, c.target.Room)
		c.total = room.MessagesCount
		return err
	}
	id, err := web.PathID(c.Request, "message")
	if err != nil {
		return err
	}
	c.target.ID = id
	ref := chat.MessageRef{Room: c.target.Room, ID: id, Viewer: accounts.Viewer{UserID: c.actor}}
	c.canEdit, err = ref.CanEdit(ctx, db)
	return err
}

func (c *BotAccess) authorizeWrite(ctx context.Context) (web.Response, error) {
	return c.authorize(ctx, c.DB)
}

type BotMessages struct {
	BotAccess
	limit   chat.AttachmentLimit
	uploads *web.UploadLimit
}

func (*BotMessages) Filters() web.Filters[*BotMessages] {
	return web.Filters[*BotMessages]{{Before: (*BotMessages).authorizeWrite, Except: []string{"Index"}}}
}

func (c BotMessages) actions() web.Actions {
	c.Views = messageViews()
	return web.BindActions(c, web.Methods[*BotMessages]{
		Index:   (*BotMessages).Index,
		Create:  (*BotMessages).Create,
		Update:  (*BotMessages).Update,
		Destroy: (*BotMessages).Destroy,
	})
}

func (c *BotMessages) Create(ctx context.Context) (web.Response, error) {
	return c.withDraft(ctx, c.publish)
}

func (c *BotMessages) Update(ctx context.Context) (web.Response, error) {
	if !c.canEdit {
		return web.Head(403), nil
	}
	return c.withDraft(ctx, c.replace)
}

func (c *BotMessages) Destroy(ctx context.Context) (web.Response, error) {
	if err := c.target.Destroy(ctx, c.DB, web.Renderer(c.ViewSnapshot(), removePost)); err != nil {
		return botFailure(err)
	}
	return web.Head(204), nil
}

func (c *BotMessages) withDraft(ctx context.Context, save saveDraft) (web.Response, error) {
	r := c.Request
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil && r.Header.Get("Content-Type") != "" {
		return web.Head(400), nil
	}
	if media == "multipart/form-data" {
		return c.upload(ctx, save)
	}
	text, rejection := botText(r)
	if rejection != nil {
		return rejection, nil
	}
	return save(ctx, chat.Draft{Body: text})
}

func botText(r *http.Request) (string, web.Response) {
	text, err := io.ReadAll(io.LimitReader(r.Body, chat.MaxMessageBody+1))
	if err != nil || len(text) > chat.MaxMessageBody || !utf8.Valid(text) {
		return "", web.Head(400)
	}
	if strings.TrimSpace(string(text)) == "" {
		return "", web.Head(422)
	}
	return string(text), nil
}

func (c *BotMessages) upload(ctx context.Context, save saveDraft) (web.Response, error) {
	r := c.Request
	release, halt := c.uploads.Multipart(r, messageFormLimit(c.limit, 0), attachmentTooLarge(c.limit))
	if halt != nil {
		return halt, nil
	}
	defer release()
	part, ok := web.SingleFile(r, "attachment", math.MaxInt64)
	if !ok {
		return web.Head(400), nil
	}
	if part == nil || len(r.MultipartForm.File) != 1 {
		return web.Head(422), nil
	}
	return save.withFile(ctx, chat.Draft{}, part, c.limit)
}

func (c *BotMessages) publish(ctx context.Context, draft chat.Draft) (web.Response, error) {
	draft.Host = c.Request.Host
	id, err := draft.PublishAsBot(ctx, c.DB, c.target.Room, c.target.Key, web.Renderer(c.ViewSnapshot(), appendPost))
	if err != nil {
		return botFailure(err)
	}
	c.Header().Set("Location", c.messageURL(id))
	return web.Head(201), nil
}

func (c *BotMessages) replace(ctx context.Context, draft chat.Draft) (web.Response, error) {
	post, err := c.target.Update(ctx, c.DB, draft, web.Renderer(c.ViewSnapshot(), replacePost))
	if err != nil {
		return botFailure(err)
	}
	return web.RenderJSON(c.message(post), 200), nil
}

func botFailure(err error) (web.Response, error) {
	if report.Single(err) {
		switch {
		case errors.Is(err, chat.ErrBody), errors.Is(err, chat.ErrBoost):
			return web.Head(422), nil
		case errors.Is(err, accounts.ErrUnauthorized), errors.Is(err, accounts.ErrForbidden):
			return web.Head(403), nil
		}
	}
	return nil, err
}
