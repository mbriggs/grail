// Package rooms handles room settings, access and membership.
package rooms

import (
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

// Forms registers the type-specific URLs that overlap room members.
func Forms(app controllers.ApplicationController) web.Routes {
	base := BaseController{ApplicationController: app}
	forms := web.NewRoutes(http.NewServeMux()).Scope(paths.Rooms)
	for _, kind := range []string{chat.Open, chat.Closed, chat.Direct} {
		forms.Resources(helpers.RoomSegment(kind), "id", RoomFormsController{BaseController: base, Kind: kind}.actions())
	}
	return forms
}
