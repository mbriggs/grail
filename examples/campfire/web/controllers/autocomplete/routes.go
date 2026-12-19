// Package autocomplete serves the editor prompts and user picker.
package autocomplete

import (
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/web"
)

func Register(root web.Routes, base controllers.ApplicationController) {
	users := UsersController{ApplicationController: base}
	picker := UsersController{ApplicationController: base, format: web.JSON}
	emojis := CustomEmojisController{base}

	root.Collection("GET", paths.UserSuggestions, users.actions().Index)
	root.Collection("GET", paths.UserSuggestions+".json", picker.actions().Index)
	root.Collection("GET", paths.EmojiSuggestions, emojis.actions().Index)
}
