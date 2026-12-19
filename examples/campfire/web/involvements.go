package web

import (
	"context"
	"strconv"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Involvements struct{ RoomScoped }

func (ApplicationHelper) InvolvementFrame(id int64) string {
	return "involvement_room_" + strconv.FormatInt(id, 10)
}

func (c Involvements) actions() web.Actions {
	c.Heading = "Room notifications"
	show := web.Page("involvements/show", (*Involvements).Show).InFrame(func(i chat.Involvement) string {
		return ApplicationHelper{}.InvolvementFrame(i.RoomID)
	})
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*Involvements]{Show: show.Run, Update: (*Involvements).Update}, web.HTMLOnly)
}

func (c *Involvements) Show(ctx context.Context) (chat.Involvement, error) {
	return chat.RoomInvolvement(ctx, c.DB, c.UserID, c.roomID)
}

func (c *Involvements) Update(ctx context.Context) (web.Response, error) {
	mode, err := web.ParamText(c.Request, "involvement")
	if err != nil {
		return web.Head(400), nil
	}
	err = chat.ChangeInvolvement(ctx, c.DB, c.UserID, c.roomID, mode)
	if report.IsOnly(err, chat.ErrRoomInput) {
		return web.Head(422), nil
	}
	if err != nil {
		return nil, err
	}
	return c.Redirect(c.Request.URL.EscapedPath()), nil
}

func (ApplicationHelper) InvolvementPath(room int64) string {
	return roomCollection.Show(room) + "/involvement"
}

func (ApplicationHelper) InvolvementLabel(mode string) string {
	switch mode {
	case "everything":
		return "Notifying about all messages"
	case "mentions":
		return "Notifying about @ mentions"
	case "nothing":
		return "Notifications are off"
	default:
		return "Notifications are off and room invisible in sidebar"
	}
}
