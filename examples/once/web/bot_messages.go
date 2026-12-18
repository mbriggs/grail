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

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

// BotAccess never restores a browser session. Only the explicitly routed
// bot actions accept credentials outside the browser CSRF boundary.
type BotAccess struct {
	web.Controller
	DB       *sql.DB
	Room     int64
	actor    int64
	key      string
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

func (c *BotAccess) authenticate(ctx context.Context, db sqlite.DB) (web.Response, error) {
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
		c.Room, c.key, c.byHeader = room, key, i == 0
		c.actor = id
		return nil, nil
	}
	return c.Redirect("/session/new"), nil
}

// Check access before consuming a request body. Writes recheck under the writer lock.
func (c *BotAccess) authorizeRoom(ctx context.Context) (web.Response, error) {
	if halt, err := c.authenticate(ctx, c.DB); halt != nil || err != nil {
		return halt, err
	}
	ok, err := chat.Member(ctx, c.DB, c.actor, c.Room)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, sql.ErrNoRows
	}
	if c.Request.PathValue("message") != "" {
		id, err := web.PathID(c.Request, "message")
		if err != nil {
			return nil, err
		}
		c.target = chat.BotMessage{Room: c.Room, ID: id, Host: c.Request.Host, Key: c.key}
	}
	return nil, nil
}

type BotMessages struct {
	BotAccess
	limit   chat.AttachmentLimit
	uploads *web.UploadLimit
}

func (*BotMessages) Filters() web.Filters[*BotMessages] {
	return web.Filters[*BotMessages]{{Before: (*BotMessages).authorizeRoom, Except: []string{"Index"}}}
}

func (c BotMessages) actions() web.Actions {
	c.Views = loadViews(appendPost, replacePost, removePost)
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
	ref := chat.MessageRef{Room: c.Room, ID: c.target.ID, Viewer: accounts.Viewer{UserID: c.actor}}
	if halt, err := authorizeEdit(ctx, c.DB, ref); err != nil || halt != nil {
		return halt, err
	}
	return c.withDraft(ctx, c.replace)
}

func (c *BotMessages) Destroy(ctx context.Context) (web.Response, error) {
	render := messageStreams(c.ViewSnapshot()).Remove
	if err := c.target.Destroy(ctx, c.DB, render); err != nil {
		return botFailure(err)
	}
	return web.Head(204), nil
}

type saveDraft func(context.Context, chat.Draft) (web.Response, error)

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
	text, err := io.ReadAll(io.LimitReader(r.Body, maxMessageBody+1))
	if err != nil || len(text) > maxMessageBody || !utf8.Valid(text) {
		return "", web.Head(400)
	}
	if strings.TrimSpace(string(text)) == "" {
		return "", web.Head(422)
	}
	return string(text), nil
}

func (c *BotMessages) upload(ctx context.Context, save saveDraft) (web.Response, error) {
	r := c.Request
	limit := int64(c.limit)
	if limit == 0 {
		limit = math.MaxInt64 - (64 << 10)
	}
	r.Body = http.MaxBytesReader(nil, r.Body, limit+(64<<10))
	err := r.ParseMultipartForm(1 << 20)
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	var tooLarge *http.MaxBytesError
	if err != nil && !errors.As(err, &tooLarge) {
		return web.Head(400), nil
	}
	part, ok := web.SingleFile(r, "attachment", math.MaxInt64)
	if !ok {
		return web.Head(400), nil
	}
	if tooLarge != nil || part != nil && part.Size > limit {
		return attachmentTooLarge(c.limit), nil
	}
	if part == nil || len(r.MultipartForm.File) != 1 {
		return web.Head(422), nil
	}
	release, ok := c.uploads.Try()
	if !ok {
		c.Header().Set("Retry-After", "1")
		return web.Head(503), nil
	}
	defer release()
	file, err := storage.OpenUpload(part)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return save(ctx, chat.Draft{File: file, Limit: int64(c.limit)})
}

func (c *BotMessages) publish(ctx context.Context, draft chat.Draft) (web.Response, error) {
	render := messageStreams(c.ViewSnapshot()).Append
	id, err := draft.PublishAsBot(ctx, c.DB, c.Room, c.key, render)
	if err != nil {
		return botFailure(err)
	}
	c.Header().Set("Location", c.messageURL(id))
	return web.Head(201), nil
}

func (c *BotMessages) replace(ctx context.Context, draft chat.Draft) (web.Response, error) {
	render := messageStreams(c.ViewSnapshot()).Replace
	post, err := c.target.Update(ctx, c.DB, draft, render)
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
