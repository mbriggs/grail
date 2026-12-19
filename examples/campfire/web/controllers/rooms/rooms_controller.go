package rooms

import (
	"context"
	"database/sql"
	"html/template"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

type RoomsController struct {
	BaseController
	helpers.MessageHelper
	helpers.AccountHelper
	FileLimit chat.AttachmentLimit
	PushKey   string
	Streams   *signed.Verifier[int64]
}

var roomTimeline = web.Page("rooms/show", (*RoomsController).timeline)

func Timeline(app controllers.ApplicationController, streams *signed.Verifier[int64], limit chat.AttachmentLimit, pushKey string) web.Actions {
	c := RoomsController{BaseController: BaseController{ApplicationController: app}, Streams: streams, FileLimit: limit, PushKey: pushKey}
	c.LoadViews(roomTimeline, emptyRooms, helpers.MessageCard)
	return web.BindActions(c, web.Methods[*RoomsController]{
		Index: (*RoomsController).Index, Show: (*RoomsController).Show, Destroy: (*RoomsController).Destroy,
		Custom: web.Custom[*RoomsController]{"Welcome": (*RoomsController).Welcome},
	}, web.HTMLOnly)
}

func (c *RoomsController) Destroy(ctx context.Context) (web.Response, error) {
	id, err := web.PathID(c.Request, "room")
	if err != nil {
		return c.missingRoom()
	}
	return c.destroyRoom(ctx, id, "")
}

// Welcome can render the empty page or redirect to the last room.
var emptyRooms = web.Page("rooms/empty", (*RoomsController).Alert)

func (c *RoomsController) Index(ctx context.Context) (web.Response, error) {
	id, err := chat.NewestRoom(ctx, c.DB, c.UserID)
	return c.openRoom(ctx, id, err)
}

func (c *RoomsController) Welcome(ctx context.Context) (web.Response, error) {
	id, err := c.LastRoom(ctx)
	return c.openRoom(ctx, id, err)
}

func (c *RoomsController) openRoom(ctx context.Context, id int64, err error) (web.Response, error) {
	if report.IsOnly(err, sql.ErrNoRows) {
		c.Heading = "No rooms yet"
		return emptyRooms.Run(c, ctx)
	}
	if err != nil {
		return nil, err
	}
	return c.Redirect(paths.Room(id)), nil
}

type timeline struct {
	controllers.Feedback
	FileLimit  chat.AttachmentLimit
	ID, Anchor int64
	OpenedAt   int64
	chat.Timeline
	Action, Stream string
}

func (timeline) PageSize() int { return chat.HistoryPageSize }

func (c *RoomsController) Show(ctx context.Context) (web.Response, error) {
	return c.roomResult(roomTimeline.Run(c, ctx))
}

func (c *RoomsController) timeline(ctx context.Context) (timeline, error) {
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
		Stream: stream, Action: string(helpers.RoomMessages(id)),
		Feedback: messages, FileLimit: c.FileLimit,
	}, nil
}

func (c *RoomsController) MessageCards(posts []chat.Post) (template.HTML, error) {
	return helpers.RenderCards(c, helpers.MessageCard, posts)
}
