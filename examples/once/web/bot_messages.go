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
	c.Views = loadViews(appendPost)
	return web.BindActions(c, web.Methods[*BotMessages]{Index: (*BotMessages).Index, Create: (*BotMessages).Create}, botRequests)
}

func botRequests(next http.HandlerFunc) http.HandlerFunc {
	return web.RequestIDs(web.ReportErrors(next)).ServeHTTP
}

func (c *BotMessages) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil && r.Header.Get("Content-Type") != "" {
		return status(400), nil
	}
	if media == "multipart/form-data" {
		return c.upload(ctx)
	}
	text, err := io.ReadAll(io.LimitReader(r.Body, (64<<10)+1))
	if err != nil || len(text) > 64<<10 || !utf8.Valid(text) {
		return status(400), nil
	}
	if strings.TrimSpace(string(text)) == "" {
		return status(422), nil
	}
	return c.publish(ctx, domain.Draft{Body: string(text)})
}

func (c *BotMessages) upload(ctx context.Context) (web.Response, error) {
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
		return status(400), nil
	}
	part, ok := web.SingleFile(r, "attachment", math.MaxInt64)
	if !ok {
		return status(400), nil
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
		return status(422), nil
	}
	release, ok := c.uploads.Try()
	if !ok {
		c.Header().Set("Retry-After", "1")
		return status(503), nil
	}
	defer release()
	file, err := storage.OpenUpload(part)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return c.publish(ctx, domain.Draft{File: file, Limit: int64(c.limit)})
}

func (c *BotMessages) publish(ctx context.Context, draft domain.Draft) (web.Response, error) {
	render := appendPost.Renderer(c.ViewSnapshot(), ApplicationHelper{})
	id, err := draft.PublishAsBot(ctx, c.DB, c.Room, c.key, render)
	if report.Single(err) && errors.Is(err, domain.ErrBody) {
		return status(422), nil
	}
	if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
		return status(403), nil
	}
	if err != nil {
		return nil, err
	}
	path := web.Paths("/rooms").Nested(c.Room, "messages").Show(id)
	c.Header().Set("Location", absoluteURL(c.Request, path))
	return status(201), nil
}

func absoluteURL(r *http.Request, path string) string {
	path, query, _ := strings.Cut(path, "?")
	u := url.URL{Scheme: "http", Host: r.Host, Path: path, RawQuery: query}
	if web.IsHTTPS(r) {
		u.Scheme = "https"
	}
	return u.String()
}
