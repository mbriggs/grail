package controllers

import (
	"context"

	"github.com/mbriggs/grail/web"
)

// RoomScopedController parses the parent route after authentication. Domain operations
// check membership when they read or change the room.
type RoomScopedController struct {
	ApplicationController
	RoomID int64
}

func (*RoomScopedController) Filters() web.Filters[*RoomScopedController] {
	return web.Filters[*RoomScopedController]{{Before: (*RoomScopedController).setRoom}}
}

func (c *RoomScopedController) setRoom(context.Context) (web.Response, error) {
	id, err := web.PathID(c.Request, "room")
	c.RoomID = id
	return nil, err
}
