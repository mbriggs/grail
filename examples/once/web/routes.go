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
	base := ApplicationController{DB: db, Alerts: alerts}
	sessions, resets, err := authenticationActions(base)
	if err != nil {
		return nil, err
	}

	root := web.NewRoutes(mux)
	registration := Registration{ApplicationController: base}
	root.Resource("first_run", FirstRuns{registration}.actions())
	root.Resource("join/{code}", Users{registration}.actions())

	account := Account{base}.actions()
	mux.HandleFunc("GET /account/edit", account.Edit)
	mux.HandleFunc("POST /account/join_code", account.Create)

	rooms := Rooms{base, names}.actions()
	mux.HandleFunc("GET /{$}", rooms.Index)
	root.Resources("rooms", "room", rooms).Resources("messages", "id", Messages{base}.actions())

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
