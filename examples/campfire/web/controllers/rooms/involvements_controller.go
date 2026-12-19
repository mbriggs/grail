package rooms

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type InvolvementsController struct {
	controllers.RoomScopedController
}

func Involvement(scope controllers.RoomScopedController) web.Actions {
	c := InvolvementsController{scope}
	c.Heading = "Room notifications"
	show := web.Page("involvements/show", (*InvolvementsController).Show).InFrame(func(i chat.Involvement) string {
		return helpers.UserHelper{}.InvolvementFrame(i.RoomID)
	})
	c.LoadViews(show)
	return web.BindActions(c, web.Methods[*InvolvementsController]{Show: show.Run, Update: (*InvolvementsController).Update}, web.HTMLOnly)
}

func (c *InvolvementsController) Show(ctx context.Context) (chat.Involvement, error) {
	return chat.RoomInvolvement(ctx, c.DB, c.UserID, c.RoomID)
}

func (c *InvolvementsController) Update(ctx context.Context) (web.Response, error) {
	mode, err := web.ParamText(c.Request, "involvement")
	if err != nil {
		return web.Head(400), nil
	}
	err = chat.ChangeInvolvement(ctx, c.DB, c.UserID, c.RoomID, mode)
	if report.IsOnly(err, chat.ErrRoomInput) {
		return web.Head(422), nil
	}
	if err != nil {
		return nil, err
	}
	return c.Redirect(c.Request.URL.EscapedPath()), nil
}
