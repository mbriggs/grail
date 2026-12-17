package web

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Involvements struct{ ApplicationController }

func (c Involvements) actions() web.Actions {
	show := web.Page("involvements/show", (*Involvements).Show).WithoutLayout()
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*Involvements]{Show: show.Run, Update: (*Involvements).Update}, web.HTMLOnly)
}

func (c *Involvements) Show(ctx context.Context) (domain.Involvement, error) {
	id, err := web.PathID(c.Request, "room")
	if err != nil {
		return domain.Involvement{}, err
	}
	return domain.RoomInvolvement(ctx, c.DB, c.UserID, id)
}

func (c *Involvements) Update(ctx context.Context) (web.Response, error) {
	id, err := web.PathID(c.Request, "room")
	if err != nil {
		return nil, err
	}
	mode, err := web.FormText(c.Request, "involvement")
	if err != nil {
		return web.Head(400), nil
	}
	err = domain.ChangeInvolvement(ctx, c.DB, c.UserID, id, mode)
	if report.Single(err) && errors.Is(err, domain.ErrRoomInput) {
		return web.Head(422), nil
	}
	if err != nil {
		return nil, err
	}
	return c.Redirect(c.Request.URL.EscapedPath()), nil
}

func (ApplicationHelper) InvolvementPath(room int64) string {
	return web.Paths("/rooms").Show(room) + "/involvement"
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
