package web

import (
	"database/sql"
	"embed"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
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

type routes struct {
	streams    *signed.Verifier[int64]
	uploads    *web.UploadLimit
	pushLookup accounts.LookupIP
}

func (r routes) register(base ApplicationController, public *http.ServeMux) (web.Routes, web.RouteGroup, web.Routes) {
	mux := http.NewServeMux()
	root := web.NewRoutes(mux)
	roomActions := Rooms{base, r.streams}.actions()
	mux.HandleFunc("GET /{$}", roomActions.Custom("Welcome"))

	// Sign-in and registration
	access := Access{ApplicationController: base, SupportEmail: os.Getenv("SUPPORT_EMAIL")}
	session := root.Resource(paths.Session, Sessions{access}.actions())
	session.Resources(paths.Transfers, "token", Transfers{base}.actions())
	if base.MailLinks.Enabled() {
		root.Resources(paths.PasswordResets, "token", PasswordResets{access}.actions())
	}

	registration := Registration{Access: access}
	root.Resource("first_run", FirstRuns{registration}.actions())

	invited := Invited{registration}
	join := root.Resource(paths.Invitations+"/{"+inviteParam+"}", Users{invited}.actions())
	join.Resource(paths.EmailVerification, EmailVerifications{invited}.actions())

	// Account administration
	account := Account{base}.actions()
	root.Resource(paths.Account, web.Actions{Edit: account.Edit, Update: account.Update})
	root.Resource(joinCodeResource, web.Actions{Create: account.Create})
	root.Resources(paths.Emojis, "id", CustomEmojis{ApplicationController: base}.actions())

	botActions := Bots{base}.actions()
	bot := root.Resources(botsResource, "id", botActions)
	bot.Resource("key", web.Actions{Update: botActions.Custom("ResetKey")})

	importActions := Imports{base, r.uploads}.actions()
	archive := root.Resources(importResource, "id", importActions)
	archive.Member("POST", "retry", importActions.Custom("Retry"))

	// Cacheable reads bypass browser forms so they never issue a CSRF cookie.
	styles := CustomStyles{base}.actions()
	public.HandleFunc("GET "+stylesPath, styles.Show)
	root.Resource(stylesResource, web.Actions{Edit: styles.Edit, Update: styles.Update})

	logos := Logos{base}.actions()
	public.HandleFunc("GET "+paths.LogoPath, logos.Show)
	root.Resource(paths.Logo, web.Actions{Destroy: logos.Destroy})

	// People and personal settings
	people := People{base}.actions()
	root.Resources(peopleResource, "id", web.Actions{
		Index: people.Index, Update: people.Update, Destroy: people.Destroy,
	})
	user := root.Resources(paths.Users, "id", web.Actions{Show: people.Show})
	user.Resource(banResource, Bans{base}.actions())

	env := os.Getenv("GRAIL_ENV")
	me := root.Scope(paths.Me)
	me.Resource(sidebarResource, Sidebars{base}.actions())
	me.Resource(profileResource, ProfilesController{base, env == "" || env == "development"}.actions())

	avatars := AvatarsController{base}.actions()
	public.HandleFunc("GET "+paths.AvatarPath("{token}"), avatars.Show)
	me.Resource(paths.Avatar, web.Actions{Destroy: avatars.Destroy})

	device := me.Resources(paths.Subscriptions, "id", PushSubscriptions{base, r.pushLookup}.actions())
	device.Resource(testNotifications, TestNotifications{base}.actions())

	// Search and autocomplete
	searchActions := Searches{base}.actions()
	search := root.Resources(searchResource, "id", searchActions)
	search.Collection("DELETE", clearSearches, searchActions.Custom("Clear"))

	suggestions := root.Scope(suggestionScope)
	suggestions.Collection("GET", suggestUsers, UserSuggestions{base, ""}.actions().Index)
	suggestions.Collection("GET", suggestUsers+".json", UserSuggestions{base, web.JSON}.actions().Index)
	suggestions.Resources(suggestEmojis, "id", EmojiSuggestions{base}.actions())

	// Rooms and messages
	scoped := RoomScoped{ApplicationController: base}
	room := root.Resources(paths.Rooms, "room", roomActions)
	room.Resource("involvement", Involvements{scoped}.actions())
	message := room.Resources(paths.Messages, "id", Messages{RoomScoped: scoped}.actions())
	message.Resource("attachment", Attachments{scoped}.actions())

	post := root.Scope(boostParent + "/{message}")
	post.Resources(boostResource, "id", Boosts{ApplicationController: base}.actions())
	root.Resource("unfurl_link", UnfurlLinks{base}.actions())

	// grail:resources

	// As in Rails, /rooms/opens/messages matches the nested resource first,
	// /rooms/opens/@43 matches the anchor, then /rooms/opens/43 matches the form.
	anchor := room.PrefixedMember("GET", "@{message}", roomActions.Show)
	forms := web.NewRoutes(http.NewServeMux()).Scope(paths.Rooms)
	for _, kind := range []string{chat.Open, chat.Closed, chat.Direct} {
		forms.Resources(roomSegments[kind], "id", RoomForms{ApplicationController: base, Kind: kind}.actions())
	}
	return root, anchor, forms
}

func (r routes) botAPI(base ApplicationController) web.Routes {
	api := web.NewRoutes(http.NewServeMux())
	bots := BotMessages{BotAccess: BotAccess{DB: base.DB}, limit: base.FileLimit, uploads: r.uploads}
	boosts := BotBoosts{BotAccess: bots.BotAccess}
	api.Scope(paths.Rooms+"/{room}/{bot_key}").
		Resources(paths.Messages, "message", bots.actions()).
		Resources("boosts", "id", boosts.actions())
	return api
}

//go:embed assets/*
var assets embed.FS

// All instances serve the same embedded files. Hash the media catalog once.
var staticAssets = sync.OnceValues(func() (*web.Assets, error) {
	return web.LoadAssets(assets, "assets")
})

//go:embed public/404.html
var notFound string

//go:embed public/500.html
var serverError string

//go:embed service-worker.js
var worker embed.FS

type Application struct {
	http.Handler
	Sockets *actioncable.Server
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
		Version: appVersion(os.Getenv("APP_VERSION"), revision), revision: revision,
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
	r := routes{streams: names, uploads: uploads, pushLookup: lookup}
	root, anchor, forms := r.register(base, public)
	public.HandleFunc("GET /webmanifest.json", web.Action(Manifest{DB: base.DB}, (*Manifest).Show))
	public.HandleFunc("GET /qr_code/{id}", qrCode)
	public.Handle("GET /assets/{name}", static)
	public.HandleFunc("GET /service-worker.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		http.ServeFileFS(w, r, worker, "service-worker.js")
	})
	public.Handle("GET /cable", sockets)
	protect := func(next http.Handler) http.Handler {
		return browserForms(next, uploads, config.FileLimit)
	}
	dynamic := web.BrowserRoutes(protect, r.botAPI(base), root, anchor, forms)
	public.Handle("/", web.RequestIDs(web.ReportErrors(dynamic)))
	return &Application{public, sockets}, nil
}

func appVersion(version, revision string) string {
	if strings.TrimSpace(version) != "" {
		return version
	}
	if strings.TrimSpace(revision) != "" {
		return revision
	}
	return "0"
}

func browserForms(handler http.Handler, uploads *web.UploadLimit, limit chat.AttachmentLimit) http.Handler {
	handler = web.ErrorPages{NotFound: notFound, InternalServerError: serverError}.Handler(handler)
	const imageFormLimit = max(accounts.AvatarLimit, accounts.LogoLimit) + (64 << 10)
	forms := web.FormProtection{SessionCookie: sessionCookie, MaxBytes: (1 << 20) + (64 << 10)}
	forms.MaxMultipartBytes = max(imageFormLimit, messageFormLimit(limit, chat.MaxMessageBody))
	if os.Getenv("DISABLE_CONTENT_SECURITY_POLICY") != "true" {
		policy := web.ScriptPolicy{Scripts: []string{"/assets/"}, Worker: "/service-worker.js"}
		handler = policy.Handler(handler)
	}
	// The action checks the administrator before reading the archive.
	forms.StreamLimits = map[string]int64{"POST " + string(importPaths): math.MaxInt64}
	return forms.Handler(uploads.Handler(handler))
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

func (ApplicationHelper) SessionPath() string  { return paths.SessionPath }
func (ApplicationHelper) SignInPath() string   { return paths.SignIn }
func (*Sessions) NewPasswordResetPath() string { return paths.NewReset }

const (
	inviteParam                = "code"
	editAccountPath            = paths.AccountPath + "/edit"
	stylesResource             = paths.Account + "/custom_styles"
	stylesPath                 = "/" + stylesResource
	botsResource               = paths.Account + "/bots"
	peopleResource             = paths.Account + "/users"
	joinCodeResource           = paths.Account + "/join_code"
	importResource             = paths.Account + "/imports"
	importPaths      web.Paths = "/" + importResource
)

func (ApplicationHelper) AccountPath() string     { return paths.AccountPath }
func (ApplicationHelper) EditAccountPath() string { return editAccountPath }
func (ApplicationHelper) StylesPath() string      { return stylesPath }
func (ApplicationHelper) EditStylesPath() string  { return stylesPath + "/edit" }
func (ApplicationHelper) BotsPath() string        { return "/" + botsResource }
func (ApplicationHelper) EmojisPath() string      { return paths.EmojisPath }
func (ApplicationHelper) PeoplePath() string      { return "/" + peopleResource }
func (ApplicationHelper) JoinCodePath() string    { return "/" + joinCodeResource }
func (ApplicationHelper) NewImportPath() string   { return importPaths.New() }
func (*Imports) ImportsPath() string              { return string(importPaths) }

const (
	profileResource   = "profile"
	profilePath       = "/" + paths.Me + "/" + profileResource
	sidebarResource   = "sidebar"
	testNotifications = "test_notifications"
	banResource       = "ban"
)

func (ApplicationHelper) UserPath(id int64) string { return web.Paths(paths.UsersPath).Show(id) }
func (ApplicationHelper) ProfilePath() string      { return profilePath }
func (ApplicationHelper) SidebarPath() string      { return "/" + paths.Me + "/" + sidebarResource }
func (ApplicationHelper) PushPath() string         { return paths.SubscriptionsPath }

const (
	searchResource  = "searches"
	searchPath      = "/" + searchResource
	clearSearches   = "clear"
	suggestionScope = "autocompletable"
	suggestUsers    = "users"
	suggestEmojis   = "custom_emojis"
)

func (ApplicationHelper) SearchesPath() string { return searchPath }
func (*Searches) ClearSearchesPath() string    { return searchPath + "/" + clearSearches }
func (ApplicationHelper) UserSuggestionsPath() string {
	return "/" + suggestionScope + "/" + suggestUsers
}
func (ApplicationHelper) EmojiSuggestionsPath() string {
	return "/" + suggestionScope + "/" + suggestEmojis
}

const boostParent = "messages"
const boostResource = "boosts"

func (ApplicationHelper) BoostPaths(message int64) web.Paths {
	return web.Paths("/"+boostParent).Nested(message, boostResource)
}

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
