package web

import (
	"crypto/rand"
	"database/sql"
	"embed"
	"net/http"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

//go:embed assets/*
var assets embed.FS

type Application struct {
	http.Handler
	Sockets *actioncable.Server
}

func Routes(db *sql.DB) (*Application, error) {
	mux := http.NewServeMux()

	var key [32]byte
	rand.Read(key[:])
	alerts, err := web.NewFlashStore[string]("alerts", 5*time.Minute, key[:])
	if err != nil {
		return nil, err
	}
	var streamKey [32]byte
	rand.Read(streamKey[:])
	names, err := signed.New[int64]("room/messages", streamKey[:])
	if err != nil {
		return nil, err
	}
	streams := roomStreams{db, names, cable.Stream{Source: cable.SQLite{DB: db}}.Shared()}
	sockets := &actioncable.Server{Connect: streams.connect}
	static, err := web.LoadAssets(assets, "assets")
	if err != nil {
		return nil, err
	}
	root := web.NewRoutes(mux)

	setup := FirstRuns{ApplicationController: ApplicationController{DB: db, Heading: "Set up Campfire", Paths: "/first_run"}, Alerts: alerts}
	first := web.Page("first_runs/show", (*FirstRuns).Show)
	setup.Views = loadViews(first)
	root.Resource("first_run", web.BindActions(setup, web.Methods[*FirstRuns]{Show: first.Run, Create: (*FirstRuns).Create}, htmlOnly))

	join := setup
	join.Join = true
	join.Heading = "Sign up"
	guest := web.BindActions(join, web.Methods[*FirstRuns]{Show: first.Run, Create: (*FirstRuns).Create}, htmlOnly)
	mux.HandleFunc("GET /join/{code}", guest.Show)
	mux.HandleFunc("POST /join/{code}", guest.Create)

	account := Account{ApplicationController{DB: db, Heading: "Invite people", Paths: "/"}}
	invitation := web.Page("account/edit", (*Account).Edit)
	account.Views = loadViews(invitation)
	admin := web.BindActions(account, web.Methods[*Account]{Edit: invitation.Run, Create: (*Account).Reset}, htmlOnly)
	mux.HandleFunc("GET /account/edit", admin.Edit)
	mux.HandleFunc("POST /account/join_code", admin.Create)

	rooms := Rooms{ApplicationController{DB: db, Heading: "Campfire", Paths: "/rooms"}, names}
	room := web.Page("rooms/show", (*Rooms).Show)
	rooms.Views = loadViews(room)
	actions := web.BindActions(rooms, web.Methods[*Rooms]{Show: room.Run, Index: (*Rooms).Welcome}, htmlOnly)
	roomRoutes := root.Resources("rooms", "room", actions)

	messages := Messages{ApplicationController{DB: db, Paths: "/rooms"}}
	messages.Views = loadViews(appendPost)
	roomRoutes.Resources("messages", "id", web.BindActions(messages, web.Methods[*Messages]{Create: (*Messages).Create}))
	mux.HandleFunc("GET /{$}", actions.Index)

	sessions, resets, authErr := authenticationActions(db, alerts)
	if authErr != nil {
		return nil, authErr
	}
	root.Resource("session", sessions)
	if resets != nil {
		mux.HandleFunc("GET /session/password_resets/new", resets.New)
		mux.HandleFunc("POST /session/password_resets", resets.Create)
		mux.HandleFunc("GET /session/password_resets/{token}", resets.Edit)
		mux.HandleFunc("PATCH /session/password_resets/{token}", resets.Update)
	}
	// grail:resources
	public := http.NewServeMux()
	public.Handle("GET /assets/{name}", static)
	public.Handle("GET /cable", sockets)
	public.Handle("/", web.FormProtection{SessionCookie: sessionCookie, MaxBytes: (1 << 20) + (64 << 10)}.Handler(web.RequestIDs(web.ReportErrors(mux))))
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
