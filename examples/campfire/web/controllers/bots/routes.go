// Package bots serves the token-authenticated Campfire API.
package bots

import (
	"database/sql"
	"io/fs"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

// Register mounts the bot endpoints on the API side of web.BrowserRoutes.
func Register(api web.Routes, db *sql.DB, limit chat.AttachmentLimit, uploads *web.UploadLimit, files fs.FS) {
	views := web.MustLoadApplicationViews(files,
		helpers.AppendPost, helpers.ReplacePost, helpers.RemovePost,
		helpers.AppendBoost, helpers.RemoveBoost,
	)
	access := AccessController{Controller: web.Controller{Views: views}, DB: db}
	messages := MessagesController{AccessController: access, limit: limit, uploads: uploads}
	boosts := BoostsController{AccessController: access}
	api.Scope(paths.Rooms+"/{room}/{bot_key}").
		Resources(paths.Messages, "message", messages.actions()).
		Resources("boosts", "id", boosts.actions())
}
