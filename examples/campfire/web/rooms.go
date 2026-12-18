package web

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

// RoomScoped parses the parent route after authentication. Domain operations
// check membership when they read or change the room.
type RoomScoped struct {
	ApplicationController
	roomID int64
}

func (*RoomScoped) Filters() web.Filters[*RoomScoped] {
	return web.Filters[*RoomScoped]{{Before: (*RoomScoped).setRoom}}
}

func (c *RoomScoped) setRoom(context.Context) (web.Response, error) {
	id, err := web.PathID(c.Request, "room")
	c.roomID = id
	return nil, err
}

type Rooms struct {
	ApplicationController
	Streams *signed.Verifier[int64]
}

var roomTimeline = web.Page("rooms/show", (*Rooms).timeline)

func (c Rooms) actions() web.Actions {
	c.Paths = "/rooms"
	c.Views = loadViews(roomTimeline, emptyRooms, messageCard)
	return web.BindActions(c, web.Methods[*Rooms]{
		Index: (*Rooms).Index, Show: (*Rooms).Show, Destroy: (*Rooms).Destroy,
		Custom: web.Custom[*Rooms]{"Welcome": (*Rooms).Welcome},
	}, web.HTMLOnly)
}

func (c *ApplicationController) missingRoom() (web.Response, error) {
	return c.redirectAlert("/", "Room not found or inaccessible")
}

func (c *Rooms) Destroy(ctx context.Context) (web.Response, error) {
	id, err := web.PathID(c.Request, "room")
	if err != nil {
		return c.missingRoom()
	}
	return c.destroyRoom(ctx, id, "")
}

func (c *ApplicationController) destroyRoom(ctx context.Context, id int64, namespace string) (web.Response, error) {
	err := chat.DestroyRoom(ctx, c.DB, c.UserID, id, namespace)
	return c.roomResult(web.RedirectTo("/", 302), err)
}

// A stale room link takes the reader home. Nested requests for messages
// and files keep their own error responses.
func (c *ApplicationController) roomResult(page web.Response, err error) (web.Response, error) {
	if report.IsOnly(err, sql.ErrNoRows) {
		return c.missingRoom()
	}
	if report.IsOnly(err, accounts.ErrForbidden) {
		return web.Head(403), nil
	}
	if err != nil {
		return nil, err
	}
	return page, nil
}

// Welcome can render the empty page or redirect to the last room.
var emptyRooms = web.Page("rooms/empty", (*Rooms).alert)

func (c *Rooms) Index(ctx context.Context) (web.Response, error) {
	id, err := chat.NewestRoom(ctx, c.DB, c.UserID)
	return c.openRoom(ctx, id, err)
}

func (c *Rooms) Welcome(ctx context.Context) (web.Response, error) {
	id, err := c.lastRoom(ctx)
	return c.openRoom(ctx, id, err)
}

func (c *ApplicationController) lastRoom(ctx context.Context) (int64, error) {
	var id int64
	if cookie, err := c.Request.Cookie("last_room"); err == nil {
		id, _ = strconv.ParseInt(cookie.Value, 10, 64)
	}
	return chat.LastRoom(ctx, c.DB, c.UserID, id)
}

func (c *ApplicationController) backToRoom(ctx context.Context) (string, error) {
	return roomPath(c.lastRoom(ctx))
}

func roomPath(id int64, err error) (string, error) {
	if report.IsOnly(err, sql.ErrNoRows) {
		return "/", nil
	}
	if err != nil {
		return "", err
	}
	return web.Paths("/rooms").Show(id), nil
}

func (c *Rooms) openRoom(ctx context.Context, id int64, err error) (web.Response, error) {
	if report.IsOnly(err, sql.ErrNoRows) {
		c.Heading = "No rooms yet"
		return emptyRooms.Run(c, ctx)
	}
	if err != nil {
		return nil, err
	}
	return c.Redirect(c.Paths.Show(id)), nil
}

type timeline struct {
	feedback
	FileLimit  chat.AttachmentLimit
	ID, Anchor int64
	OpenedAt   int64
	chat.Timeline
	Action, Stream string
}

func (timeline) PageSize() int { return chat.HistoryPageSize }

func (c *ApplicationController) rememberRoom(id int64) {
	cookie := http.Cookie{Name: "last_room", Path: "/", Value: strconv.FormatInt(id, 10), HttpOnly: true, Secure: web.IsHTTPS(c.Request), SameSite: http.SameSiteLaxMode, Expires: time.Now().UTC().AddDate(20, 0, 0)}
	c.Header().Add("Set-Cookie", cookie.String())
}

func (c *Rooms) Show(ctx context.Context) (web.Response, error) {
	return c.roomResult(roomTimeline.Run(c, ctx))
}

func (c *Rooms) timeline(ctx context.Context) (timeline, error) {
	id, err := web.PathID(c.Request, "room")
	if err != nil {
		return timeline{}, err
	}
	// Missing or malformed anchors open the newest page.
	anchor, _ := web.PathID(c.Request, "message")
	history := chat.History{Host: c.Request.Host, Room: id, Viewer: c.UserID}
	if anchor != 0 {
		history.Around = []int64{anchor}
	}
	// Use the server clock before the snapshot. A push for a later post
	// can beat the page to the browser while Cable is still connecting.
	openedAt := time.Now().UnixMicro()
	page, err := history.Timeline(ctx, c.DB)
	if err != nil {
		return timeline{}, err
	}
	c.Heading = page.Name
	stream, err := c.Streams.SignURL(id, time.Time{})
	if err != nil {
		return timeline{}, err
	}
	c.rememberRoom(id)
	messages, _ := c.Alerts.TakeFor(c, c.Request, "/")
	return timeline{
		Timeline: page, ID: id, Anchor: anchor, OpenedAt: openedAt,
		Stream: stream, Action: string(roomMessages(id)),
		feedback: messages, FileLimit: c.FileLimit,
	}, nil
}

type Sidebars struct{ ApplicationController }

var sidebar = web.View[*Sidebars, chat.Sidebar]("rooms/sidebar.html.grail")

func (c Sidebars) actions() web.Actions {
	c.Views = loadViews(sidebar)
	return web.BindActions(c, web.Methods[*Sidebars]{Show: (*Sidebars).Show}, web.HTMLOnly)
}

func (c *Sidebars) Show(ctx context.Context) (web.Response, error) {
	data, err := chat.SidebarFor(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	return web.RenderPrivate(c, sidebar, data), nil
}
