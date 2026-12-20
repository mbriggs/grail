// Package users serves the signed-in user's profile, devices and sidebar.
package users

import (
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/web"
)

const testNotifications = "test_notifications"

func Register(root web.Routes, direct *http.ServeMux, base controllers.ApplicationController, lookup accounts.LookupIP, development bool) {
	me := root.Scope(paths.Me)
	me.Resource(paths.Profile, ProfilesController{base, development}.actions())
	me.Resource(paths.Sidebar, SidebarsController{ApplicationController: base}.actions())

	avatars := AvatarsController{base}.actions()
	direct.HandleFunc("GET "+paths.AvatarPath("{token}"), avatars.Show)
	me.Resource(paths.Avatar, web.Actions{Destroy: avatars.Destroy})

	devices := me.Resources(paths.Subscriptions, "id", PushSubscriptionsController{ApplicationController: base, lookup: lookup}.actions())
	devices.Resource(testNotifications, TestNotificationsController{base}.actions())
}
