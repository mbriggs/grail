package web

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

type Rooms struct {
	ApplicationController
	Streams *signed.Verifier[int64]
}

func (c Rooms) actions() web.Actions {
	c.Heading, c.Paths = "Campfire", "/rooms"
	show := web.Page("rooms/show", (*Rooms).Show)
	c.Views = loadViews(show, emptyRooms)
	return web.BindActions(c, web.Methods[*Rooms]{Index: (*Rooms).Welcome, Show: show.Run, Destroy: (*Rooms).Destroy}, web.HTMLOnly)
}

func (c *ApplicationController) roomID() (int64, error) {
	id, err := strconv.ParseInt(c.Request.PathValue("room"), 10, 64)
	if err != nil || id <= 0 {
		return 0, sql.ErrNoRows
	}
	return id, nil
}

func (c *Rooms) Destroy(ctx context.Context) (web.Response, error) {
	id, err := c.roomID()
	if err != nil {
		return nil, err
	}
	return c.destroyRoom(ctx, id, "")
}

func (c *ApplicationController) destroyRoom(ctx context.Context, id int64, namespace string) (web.Response, error) {
	err := domain.DestroyRoom(ctx, c.DB, c.UserID, id, namespace)
	if report.Single(err) {
		switch {
		case errors.Is(err, domain.ErrForbidden):
			return status(403), nil
		case errors.Is(err, sql.ErrNoRows):
			return c.redirectAlert("/", "Room not found or inaccessible")
		}
	}
	if err != nil {
		return nil, err
	}
	return c.found("/"), nil
}

var emptyRooms = web.Page("rooms/empty", (*Rooms).alert)

func (c *Rooms) Welcome(ctx context.Context) (web.Response, error) {
	var id int64
	if cookie, err := c.Request.Cookie("last_room"); err == nil {
		id, _ = strconv.ParseInt(cookie.Value, 10, 64)
	}
	id, err := domain.LastRoom(ctx, c.DB, c.UserID, id)
	if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
		return emptyRooms.Run(c, ctx)
	}
	if err != nil {
		return nil, err
	}
	return c.Redirect(c.Paths.Show(id)), nil
}

type timeline struct {
	ID, Anchor           int64
	Admin                bool
	Name, Action, Stream string
	Posts                []domain.Post
}

func (c *Rooms) Show(ctx context.Context) (timeline, error) {
	id, err := c.roomID()
	if err != nil {
		return timeline{}, err
	}
	name, admin, err := domain.RoomHeader(ctx, c.DB, c.UserID, id)
	if err != nil {
		return timeline{}, err
	}
	cookie := http.Cookie{Name: "last_room", Path: "/", Value: strconv.FormatInt(id, 10), HttpOnly: true, Secure: web.IsHTTPS(c.Request), SameSite: http.SameSiteLaxMode, MaxAge: 31536000}
	c.Header().Add("Set-Cookie", cookie.String())
	stream, err := c.Streams.SignURL(id, time.Time{})
	if err != nil {
		return timeline{}, err
	}
	anchor, err := strconv.ParseInt(c.Request.PathValue("message"), 10, 64)
	if err != nil || anchor < 1 {
		anchor = 0
	}
	posts, err := (domain.History{Room: id, Viewer: c.UserID, Around: anchor}).Page(ctx, c.DB)
	return timeline{Admin: admin, Stream: stream, ID: id, Anchor: anchor, Name: name, Action: c.Paths.Show(id) + "/messages", Posts: posts}, err
}

type Sidebars struct{ ApplicationController }

var sidebar = web.View[ApplicationHelper, []domain.Room]("rooms/sidebar.html.grail")

func (c Sidebars) actions() web.Actions {
	c.Views = loadViews(sidebar)
	return web.BindActions(c, web.Methods[*Sidebars]{Show: (*Sidebars).Show}, web.HTMLOnly)
}

func (c *Sidebars) Show(ctx context.Context) (web.Response, error) {
	rooms, err := domain.Directory(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	html, err := sidebar.Render(c.ViewSnapshot(), c.ApplicationHelper, rooms)
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error {
		web.ServePrivate(w, c.Request, "text/html; charset=utf-8", []byte(html))
		return nil
	}, nil
}
