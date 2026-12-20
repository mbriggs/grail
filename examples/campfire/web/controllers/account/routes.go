// Package account handles Campfire settings and member administration.
package account

import (
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/web"
)

const banResource = "ban"
const importPaths web.Paths = paths.ImportsPath

func Register(root web.Routes, public *http.ServeMux, app controllers.ApplicationController, uploads *web.UploadLimit, mailEnabled bool) {
	base := BaseController{ApplicationController: app}
	root.Resource(paths.Account, AccountsController{base, mailEnabled}.actions())
	root.Resource(paths.JoinCode, JoinCodesController{base}.actions())
	root.Resources(paths.Emojis, "id", CustomEmojisController{BaseController: base}.actions())

	bots := BotsController{base}.actions()
	bot := root.Resources(paths.Bots, "id", bots)
	bot.Resource("key", web.Actions{Update: bots.Custom("ResetKey")})

	imports := ImportsController{BaseController: base, uploads: uploads}.actions()
	archive := root.Resources(paths.Imports, "id", imports)
	archive.Member("POST", "retry", imports.Custom("Retry"))

	people := PeopleController{BaseController: base}.actions()
	root.Resources(paths.People, "id", web.Actions{Index: people.Index, Update: people.Update, Destroy: people.Destroy})
	user := root.Resources(paths.Users, "id", web.Actions{Show: people.Show})
	user.Resource(banResource, BansController{base}.actions())

	// Cacheable reads bypass browser forms so they never issue a CSRF cookie.
	styles := CustomStylesController{base}.actions()
	public.HandleFunc("GET /"+paths.Styles, styles.Show)
	root.Resource(paths.Styles, web.Actions{Edit: styles.Edit, Update: styles.Update})

	logos := LogosController{base}.actions()
	public.HandleFunc("GET "+paths.LogoPath, logos.Show)
	root.Resource(paths.Logo, web.Actions{Destroy: logos.Destroy})
}
