package bots

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
)

// AccessController never restores a browser session. Only the explicitly routed
// bot actions accept credentials outside the browser CSRF boundary.
type AccessController struct {
	web.Controller
	DB       *sql.DB
	target   chat.BotMessage
	total    int64
	actor    int64
	canEdit  bool
	byHeader bool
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

func (c *AccessController) authorize(ctx context.Context, db record.DB) (web.Response, error) {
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
		if controllers.AccountStatus(err) == http.StatusUnauthorized {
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
func (c *AccessController) lookup(ctx context.Context, db record.DB) error {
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

func (c *AccessController) authorizeWrite(ctx context.Context) (web.Response, error) {
	return c.authorize(ctx, sqlite.Wrap(c.DB))
}

func readText(r *http.Request) (string, web.Response) {
	text, err := io.ReadAll(io.LimitReader(r.Body, chat.MaxMessageBody+1))
	if err != nil || len(text) > chat.MaxMessageBody || !utf8.Valid(text) {
		return "", web.Head(400)
	}
	if strings.TrimSpace(string(text)) == "" {
		return "", web.Head(422)
	}
	return string(text), nil
}

var failure = web.ClientErrors{
	chat.ErrBody:             http.StatusUnprocessableEntity,
	chat.ErrBoost:            http.StatusUnprocessableEntity,
	accounts.ErrUnauthorized: http.StatusForbidden,
	accounts.ErrForbidden:    http.StatusForbidden,
}.Respond

const apiTime = "2006-01-02T15:04:05.000Z"

func (c *AccessController) messageURL(id int64) string {
	return c.AbsoluteURL(helpers.RoomMessages(c.target.Room).Show(id))
}

type apiUser struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	AvatarURL string `json:"avatar_url"`
}
