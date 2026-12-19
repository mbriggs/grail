package rooms

import (
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

func Register(mux *http.ServeMux, app controllers.ApplicationController, streams *signed.Verifier[int64], limit chat.AttachmentLimit, pushKey string) (web.Routes, web.RouteGroup, web.Routes) {
	base := BaseController{ApplicationController: app}
	actions := RoomsController{BaseController: base, Streams: streams, FileLimit: limit, PushKey: pushKey}.actions()
	mux.HandleFunc("GET /{$}", actions.Custom("Welcome"))
	room := web.NewRoutes(mux).Resources(paths.Rooms, "room", actions)
	scoped := controllers.RoomScopedController{ApplicationController: app}
	room.Resource("involvement", InvolvementsController{scoped}.actions())
	anchor := room.PrefixedMember("GET", "@{message}", actions.Show)

	forms := web.NewRoutes(http.NewServeMux()).Scope(paths.Rooms)
	for _, kind := range []string{chat.Open, chat.Closed, chat.Direct} {
		forms.Resources(helpers.RoomSegment(kind), "id", RoomFormsController{BaseController: base, Kind: kind}.actions())
	}
	return room, anchor, forms
}
