package messages

import (
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/web"
)

func Register(root, room web.Routes, app controllers.ApplicationController, limit chat.AttachmentLimit) {
	scoped := controllers.RoomScopedController{ApplicationController: app}
	message := room.Resources(paths.Messages, "id", MessagesController{RoomScopedController: scoped, FileLimit: limit}.actions())
	message.Resource("attachment", AttachmentsController{scoped}.actions())

	post := root.Scope(paths.BoostParent + "/{message}")
	post.Resources(paths.Boosts, "id", BoostsController{ApplicationController: app}.actions())
	root.Resource("unfurl_link", UnfurlLinksController{app}.actions())
}
