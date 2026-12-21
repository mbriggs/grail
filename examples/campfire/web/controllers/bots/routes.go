// Package bots serves the token-authenticated Campfire API.
package bots

import (
	"io/fs"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

// Register mounts the bot endpoints on the API side of web.App.Routes.
func Register(api web.Routes, store events.Store, limit chat.AttachmentLimit, uploads *web.UploadLimit, files fs.FS, devDir string) {
	views := web.MustLoadApplicationViews(files, devDir,
		helpers.AppendPost, helpers.ReplacePost, helpers.RemovePost,
		helpers.AppendBoost, helpers.RemoveBoost,
	)
	access := AccessController{Controller: web.Controller{Views: views}, Store: store}
	messages := MessagesController{AccessController: access, limit: limit, uploads: uploads}
	boosts := BoostsController{AccessController: access}
	api.Scope(paths.Rooms+"/{room}/{bot_key}").
		Resources(paths.Messages, "message", messages.actions()).
		Resources("boosts", "id", boosts.actions())
}
