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
	return web.Filters[*RoomScopedController]{{Before: web.WithPathID("room", (*RoomScopedController).setRoom)}}
}

func (c *RoomScopedController) setRoom(_ context.Context, id int64) (web.Response, error) {
	c.RoomID = id
	return nil, nil
}
