package web

import (
	"database/sql"
	"net/http"
	"os"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	accountweb "github.com/mbriggs/grail/examples/campfire/web/controllers/account"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/authentication"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/autocomplete"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/bots"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/messages"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/rooms"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/users"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

type routes struct {
	mailLinks  accounts.MailLinks
	streams    *signed.Verifier[int64]
	uploads    *web.UploadLimit
	pushLookup accounts.LookupIP
	pushKey    string
	fileLimit  chat.AttachmentLimit
}

func (r routes) handler(app controllers.ApplicationController, sockets http.Handler) (http.Handler, error) {
	// These handlers bypass form protection. Controller filters still run.
	direct := http.NewServeMux()
	direct.Handle("GET /assets/{name}", app.Assets)
	direct.HandleFunc("GET /service-worker.js", serviceWorker)
	direct.HandleFunc("GET /webmanifest.json", web.BindActions(controllers.ManifestController{DB: app.DB}, web.Methods[*controllers.ManifestController]{Show: (*controllers.ManifestController).Show}).Show)
	direct.HandleFunc("GET /qr_code/{id}", qrCode)
	direct.Handle("GET /cable", web.ReportErrors(sockets))

	// Bot credentials apply only when no browser route matches.
	api := web.NewRoutes(http.NewServeMux())
	bots.Register(api, app.DB, r.fileLimit, r.uploads, app.Files)

	root, anchor, forms := r.browser(app, direct)
	dynamic, err := r.browserApp().Routes(api, root, anchor, forms)
	if err != nil {
		return nil, err
	}
	direct.Handle("/", dynamic)
	return direct, nil
}

func (r routes) browser(app controllers.ApplicationController, direct *http.ServeMux) (web.Routes, web.RouteGroup, web.Routes) {
	mux := http.NewServeMux()
	root := web.NewRoutes(mux)
	env := os.Getenv("GRAIL_ENV")
	development := env == "" || env == "development"

	authentication.Register(root, authentication.AccessController{
		ApplicationController: app,
		MailLinks:             r.mailLinks,
		SupportEmail:          os.Getenv("SUPPORT_EMAIL"),
	})

	accountweb.Register(root, direct, app, r.uploads, r.mailLinks.Enabled())
	users.Register(root, direct, app, r.pushLookup, development)

	controllers.SearchesController{ApplicationController: app}.Register(root)
	autocomplete.Register(root, app)

	timeline := rooms.Timeline(app, r.streams, r.fileLimit, r.pushKey)
	mux.HandleFunc("GET /{$}", timeline.Custom("Welcome"))
	room := root.Resources(paths.Rooms, "room", timeline)
	scope := controllers.RoomScopedController{ApplicationController: app}
	room.Resource("involvement", rooms.Involvement(scope))
	message := room.Resources(paths.Messages, "id", messages.Posts(scope, r.fileLimit))
	message.Resource("attachment", messages.Attachment(scope))

	post := root.Scope(paths.BoostParent + "/{message}")
	post.Resources(paths.Boosts, "id", messages.Boosts(app))
	root.Resource("unfurl_link", messages.UnfurlLinks(app))

	// /rooms/opens/messages matches the nested resource first,
	// /rooms/opens/@43 the anchor, and /rooms/opens/43 the room form.
	anchor := room.PrefixedMember("GET", "@{message}", timeline.Show)
	return root, anchor, rooms.Forms(app)
}

func serviceWorker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	http.ServeFileFS(w, r, files, "service-worker.js")
}

func (r routes) browserApp() web.App {
	const imageFormLimit = max(accounts.AvatarLimit, accounts.LogoLimit) + (64 << 10)
	forms := web.FormProtection{SessionCookie: controllers.SessionCookie, MaxBytes: (1 << 20) + (64 << 10)}
	forms.MaxMultipartBytes = max(imageFormLimit, controllers.MessageFormLimit(r.fileLimit, chat.MaxMessageBody))
	// The action checks the administrator before reading the archive.
	forms.StreamLimits = map[string]int64{"POST " + paths.ImportsPath: chat.MaxImportBytes}
	app := web.App{Forms: forms, Uploads: r.uploads, NotFound: notFound, InternalServerError: serverError, DisableCSP: os.Getenv("DISABLE_CONTENT_SECURITY_POLICY") == "true"}
	if !app.DisableCSP {
		app.Scripts = &web.ScriptPolicy{Scripts: []string{"/assets/"}, Worker: "/service-worker.js"}
	}
	return app
}

func ServerHandler(db *sql.DB, trusted string) (*Application, error) {
	routes, err := Routes(db)
	if err != nil {
		return nil, err
	}
	handler, err := web.TrustProxies(routes, trusted)
	if err != nil {
		return nil, err
	}
	return &Application{web.WithHealth(handler), routes.Sockets}, nil
}
