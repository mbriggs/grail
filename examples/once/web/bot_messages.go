package web

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/once/domain"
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
	key      string
	byHeader bool
	target   domain.BotMessage
}

func (*BotAccess) Filters() web.Filters[*BotAccess] {
	return web.Filters[*BotAccess]{{Before: (*BotAccess).authenticate}}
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

func (c *BotAccess) authenticate(ctx context.Context) (web.Response, error) {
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
		id, err := domain.AuthenticateBot(ctx, c.DB, key)
		if err == domain.ErrUnauthorized {
			continue
		}
		if err != nil {
			return nil, err
		}
		ok, err := domain.Member(ctx, c.DB, id, room)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, sql.ErrNoRows
		}
		c.Room, c.key, c.byHeader = room, key, i == 0
		if c.Request.PathValue("message") != "" {
			id, err := web.PathID(c.Request, "message")
			if err != nil {
				return nil, err
			}
			c.target = domain.BotMessage{Room: room, ID: id, Host: c.Request.Host, Key: key}
		}
		return nil, nil
	}
	return c.Redirect("/session/new"), nil
}

type BotMessages struct {
	BotAccess
	limit   domain.AttachmentLimit
	uploads *web.UploadLimit
}

func (c BotMessages) actions() web.Actions {
	c.Views = loadViews(appendPost, replacePost, removePost)
	return web.BindActions(c, web.Methods[*BotMessages]{
		Index:   (*BotMessages).Index,
		Create:  (*BotMessages).Create,
		Update:  (*BotMessages).Update,
		Destroy: (*BotMessages).Destroy,
	}, botRequests)
}

func botRequests(next http.HandlerFunc) http.HandlerFunc {
	return web.RequestIDs(web.ReportErrors(next)).ServeHTTP
}

func (c *BotMessages) Create(ctx context.Context) (web.Response, error) {
	return c.withDraft(ctx, c.publish)
}

func (c *BotMessages) Update(ctx context.Context) (web.Response, error) {
	return c.withDraft(ctx, c.replace)
}

func (c *BotMessages) Destroy(ctx context.Context) (web.Response, error) {
	render := removePost.Renderer(c.ViewSnapshot(), ApplicationHelper{})
	if err := c.target.Destroy(ctx, c.DB, render); err != nil {
		return botFailure(err)
	}
	return web.Head(204), nil
}

type saveDraft func(context.Context, domain.Draft) (web.Response, error)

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
	return save(ctx, domain.Draft{Body: text})
}

func botText(r *http.Request) (string, web.Response) {
	text, err := io.ReadAll(io.LimitReader(r.Body, (64<<10)+1))
	if err != nil || len(text) > 64<<10 || !utf8.Valid(text) {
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
		return func(w http.ResponseWriter) error {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(422)
			_, err := io.WriteString(w, "Attachment is larger than "+strings.Replace(c.limit.Label(), "iB", "B", 1))
			return err
		}, nil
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
	return save(ctx, domain.Draft{File: file, Limit: int64(c.limit)})
}

func (c *BotMessages) publish(ctx context.Context, draft domain.Draft) (web.Response, error) {
	render := appendPost.Renderer(c.ViewSnapshot(), ApplicationHelper{})
	id, err := draft.PublishAsBot(ctx, c.DB, c.Room, c.key, render)
	if err != nil {
		return botFailure(err)
	}
	c.Header().Set("Location", c.messageURL(id))
	return web.Head(201), nil
}

func absoluteURL(r *http.Request, path string) string {
	path, query, _ := strings.Cut(path, "?")
	u := url.URL{Scheme: "http", Host: r.Host, Path: path, RawQuery: query}
	if web.IsHTTPS(r) {
		u.Scheme = "https"
	}
	return u.String()
}

func (c *BotMessages) replace(ctx context.Context, draft domain.Draft) (web.Response, error) {
	render := replacePost.Renderer(c.ViewSnapshot(), ApplicationHelper{})
	post, err := c.target.Update(ctx, c.DB, draft, render)
	if err != nil {
		return botFailure(err)
	}
	return web.RenderJSON(c.message(post), 200), nil
}

func botFailure(err error) (web.Response, error) {
	if report.Single(err) {
		switch {
		case errors.Is(err, domain.ErrBody), errors.Is(err, domain.ErrBoost):
			return web.Head(422), nil
		case errors.Is(err, domain.ErrUnauthorized), errors.Is(err, domain.ErrForbidden):
			return web.Head(403), nil
		}
	}
	return nil, err
}
