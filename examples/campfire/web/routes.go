package web

import (
	"cmp"
	"database/sql"
	"embed"
	"fmt"
	"math"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/internal/settings"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/webpush"
)

func (ApplicationHelper) SessionPath() string  { return paths.SessionPath }
func (ApplicationHelper) SignInPath() string   { return paths.SignIn }
func (*Sessions) NewPasswordResetPath() string { return paths.NewReset }

const roomCollection web.Paths = "/" + paths.Rooms

func (ApplicationHelper) RoomPath(id int64) string { return paths.Room(id) }

func roomMessages(room int64) web.Paths {
	return roomCollection.Nested(room, paths.Messages)
}

func (ApplicationHelper) DirectRoomsPath() string   { return string(roomPaths(chat.Direct)) }
func (ApplicationHelper) NewDirectRoomPath() string { return roomPaths(chat.Direct).New() }
func (ApplicationHelper) NewOpenRoomPath() string   { return roomPaths(chat.Open).New() }

var roomSegments = map[string]string{chat.Open: "opens", chat.Closed: "closeds", chat.Direct: "directs"}

func roomPaths(kind string) web.Paths { return roomCollection + "/" + web.Paths(roomSegments[kind]) }

func (ApplicationHelper) RoomSettings(kind string, id int64) string {
	return roomPaths(kind).Edit(id)
}

//go:embed assets/*
var assets embed.FS

// All instances serve the same embedded files. Hash the media catalog once.
var staticAssets = sync.OnceValues(func() (*web.Assets, error) {
	return web.LoadAssets(assets, "assets")
})

//go:embed service-worker.js
var worker embed.FS

type Application struct {
	http.Handler
	Sockets *actioncable.Server
}

type routes struct {
	streams    *signed.Verifier[int64]
	uploads    *web.UploadLimit
	pushLookup accounts.LookupIP
}

func (r routes) register(base ApplicationController, public, mux *http.ServeMux) (web.Routes, web.RouteGroup, web.Routes) {
	root := web.NewRoutes(mux)
	access := Access{ApplicationController: base, SupportEmail: os.Getenv("SUPPORT_EMAIL")}
	registration := Registration{Access: access}
	root.Resource("first_run", FirstRuns{registration}.actions())
	invited := Invited{registration}
	join := root.Resource("join/{code}", Users{invited}.actions())
	join.Resource("email_verification", EmailVerifications{invited}.actions())

	session := root.Resource(paths.Session, Sessions{access}.actions())
	session.Resources(paths.Transfers, "token", Transfers{base}.actions())
	if base.MailLinks.Enabled() {
		root.Resources(paths.PasswordResets, "token", PasswordResets{access}.actions())
	}

	root.Resource("unfurl_link", UnfurlLinks{base}.actions())

	me := root.Scope("users/me")
	me.Resource("sidebar", Sidebars{base}.actions())
	me.Resource("profile", Profiles{base}.actions())
	devices := me.Resources("push_subscriptions", "id", PushSubscriptions{base, r.pushLookup}.actions())
	devices.Resource("test_notifications", TestNotifications{base}.actions())
	avatars := Avatars{base}.actions()
	me.Resource("avatar", web.Actions{Destroy: avatars.Destroy})
	public.HandleFunc("GET /users/{token}/avatar", avatars.Show)

	account := Account{base}.actions()
	settings := root.Resource("account", web.Actions{Edit: account.Edit, Update: account.Update})
	imports := Imports{ApplicationController: base, uploads: r.uploads}.actions()
	settings.Resources("imports", "id", imports).Member("POST", "retry", imports.Custom("Retry"))
	settings.Resources("custom_emojis", "id", CustomEmojis{ApplicationController: base}.actions())
	bots := Bots{ApplicationController: base}.actions()
	settings.Resources("bots", "id", bots).Resource("key", web.Actions{Update: bots.Custom("ResetKey")})
	settings.Resource("join_code", web.Actions{Create: account.Create})
	styles := CustomStyles{base}.actions()
	settings.Resource("custom_styles", web.Actions{Edit: styles.Edit, Update: styles.Update})
	public.HandleFunc("GET /account/custom_styles", styles.Show)
	logos := Logos{base}.actions()
	settings.Resource("logo", web.Actions{Destroy: logos.Destroy})
	// Cacheable public reads must not issue a CSRF cookie.
	manifest := web.BindActions(Manifest{DB: base.DB}, web.Methods[*Manifest]{Show: (*Manifest).Show})
	public.HandleFunc("GET /webmanifest.json", manifest.Show)
	public.HandleFunc("GET /account/logo", logos.Show)
	people := People{ApplicationController: base}.actions()
	settings.Resources("users", "id", web.Actions{Index: people.Index, Update: people.Update, Destroy: people.Destroy})
	users := root.Resources("users", "id", web.Actions{Show: people.Show})
	users.Resource("ban", Bans{base}.actions())

	searches := Searches{base}.actions()
	root.Resources("searches", "id", searches).Collection("DELETE", "clear", searches.Custom("Clear"))

	rooms := Rooms{base, r.streams}.actions()
	mux.HandleFunc("GET /{$}", rooms.Custom("Welcome"))
	room := root.Resources(paths.Rooms, "room", rooms)
	scoped := RoomScoped{ApplicationController: base}
	room.Resource("involvement", Involvements{scoped}.actions())
	root.Scope("messages/{message}").Resources("boosts", "id", Boosts{ApplicationController: base}.actions())
	messages := room.Resources(paths.Messages, "id", Messages{RoomScoped: scoped}.actions())
	messages.Resource("attachment", web.BindActions(Attachments{scoped}, web.Methods[*Attachments]{Show: (*Attachments).Show}))
	suggestions := root.Scope("autocompletable")
	suggestions.Collection("GET", "users", UserSuggestions{base, ""}.actions().Index)
	suggestions.Collection("GET", "users.json", UserSuggestions{base, web.JSON}.actions().Index)
	suggestions.Resources("custom_emojis", "id", EmojiSuggestions{base}.actions())
	// Journey checks nested messages before the overlapping room namespaces.
	anchor := room.PrefixedMember("GET", "@{message}", rooms.Show)
	shared := web.NewRoutes(http.NewServeMux()).Scope(paths.Rooms)
	for _, kind := range []string{chat.Open, chat.Closed, chat.Direct} {
		shared.Resources(roomSegments[kind], "id", RoomForms{base, kind}.actions())
	}
	// grail:resources
	return root, anchor, shared
}

func Routes(db *sql.DB) (*Application, error) {
	return application(db, nil)
}

func application(db *sql.DB, lookup accounts.LookupIP) (*Application, error) {
	static, err := staticAssets()
	if err != nil {
		return nil, err
	}
	return applicationWithAssets(db, lookup, static)
}

func applicationWithAssets(db *sql.DB, lookup accounts.LookupIP, static *web.Assets) (*Application, error) {
	keys, err := boot.WebKeys()
	if err != nil {
		return nil, err
	}
	key, err := keys.GenerateKey("campfire flash", 32)
	if err != nil {
		return nil, err
	}
	alerts, err := web.NewFlashStore[feedback]("alerts", 5*time.Minute, key)
	if err != nil {
		return nil, err
	}
	returnKey, err := keys.GenerateKey("campfire sign-in destination", 32)
	if err != nil {
		return nil, err
	}
	destination, err := web.NewEncryptedCookie[string]("sign_in_destination", returnKey)
	if err != nil {
		return nil, err
	}
	streamKey, err := keys.GenerateKey("campfire room streams", 32)
	if err != nil {
		return nil, err
	}
	names, err := signed.New[int64]("room/messages", streamKey)
	if err != nil {
		return nil, err
	}
	streams := roomStreams{db, names, cable.Stream{Source: cable.SQLite{DB: db}}.Shared()}
	sockets := &actioncable.Server{Connect: streams.connect}
	config, err := settings.Load()
	if err != nil {
		return nil, err
	}
	revision := os.Getenv("GIT_REVISION")
	base := ApplicationController{
		destination: destination,
		DB:          db, Assets: static, Alerts: alerts, MailLinks: config.MailLinks, FileLimit: config.FileLimit,
		Limits:  cache.NewMemoryCounters(1 << 20),
		Version: cmp.Or(os.Getenv("APP_VERSION"), revision, "0"), revision: revision,
		upgrade: loadViews(web.WithLayout(upgradePage, "layouts/application")),
	}
	if key := os.Getenv("VAPID_PUBLIC_KEY"); key != "" {
		base.PushKey, err = webpush.ParsePublicKey(key)
		if err != nil {
			return nil, fmt.Errorf("VAPID_PUBLIC_KEY: %w", err)
		}
	}
	public := http.NewServeMux()
	uploads := web.NewUploadLimit(2)
	dynamic := http.NewServeMux()
	mux := http.NewServeMux()
	root, anchor, shared := routes{streams: names, uploads: uploads, pushLookup: lookup}.register(base, public, mux)
	handler := web.OrderedRoutes(root, anchor, shared)
	apiMux := http.NewServeMux()
	api := web.NewRoutes(apiMux)
	bots := BotMessages{BotAccess: BotAccess{DB: base.DB}, limit: base.FileLimit, uploads: uploads}
	boosts := BotBoosts{BotAccess: bots.BotAccess}
	api.Scope(paths.Rooms+"/{room}/{bot_key}").
		Resources(paths.Messages, "message", bots.actions()).
		Resources("boosts", "id", boosts.actions())
	public.HandleFunc("GET /qr_code/{id}", qrCode)
	public.Handle("GET /assets/{name}", static)
	public.HandleFunc("GET /service-worker.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		http.ServeFileFS(w, r, worker, "service-worker.js")
	})
	public.Handle("GET /cable", sockets)
	const imageFormLimit = max(accounts.AvatarLimit, accounts.LogoLimit) + (64 << 10)
	forms := web.FormProtection{SessionCookie: sessionCookie, MaxBytes: (1 << 20) + (64 << 10)}
	forms.MaxMultipartBytes = max(imageFormLimit, messageFormLimit(config.FileLimit, chat.MaxMessageBody))
	if os.Getenv("DISABLE_CONTENT_SECURITY_POLICY") != "true" {
		policy := web.ScriptPolicy{Scripts: []string{"/assets/"}, Worker: "/service-worker.js"}
		handler = policy.Handler(handler)
	}
	browser := uploads.Handler(handler)
	regular := forms.Handler(browser)
	// OPTIONS sees all methods. Browser method overrides can only reach
	// browser actions, even if they happen to match a bot route.
	dynamic.Handle("OPTIONS /", web.OrderedRoutes(root, api, anchor, shared))
	dynamic.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Journey tries browser messages before bot messages.
		_, first := mux.Handler(r)
		_, bot := apiMux.Handler(r)
		if first == "" && bot != "" {
			apiMux.ServeHTTP(w, r)
			return
		}
		regular.ServeHTTP(w, r)
	})

	// Only opaque exports bypass the form size limit. The action authenticates
	// the administrator before reading the stream. Multipart keeps its cap.
	forms.MaxBytes = math.MaxInt64
	stream := forms.Handler(browser)
	dynamic.HandleFunc("POST "+importsPath, func(w http.ResponseWriter, r *http.Request) {
		if importStream(r) {
			stream.ServeHTTP(w, r)
			return
		}
		regular.ServeHTTP(w, r)
	})
	public.Handle("/", web.RequestIDs(web.ReportErrors(dynamic)))
	return &Application{public, sockets}, nil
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
	root := http.NewServeMux()
	root.HandleFunc("GET /up", web.Health)
	root.HandleFunc("GET /up.json", web.Health)
	root.Handle("/", handler)
	return &Application{root, routes.Sockets}, nil
}
