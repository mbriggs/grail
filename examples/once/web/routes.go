package web

import (
	"crypto/rand"
	"net/http"
	"time"

	"database/sql"
	"github.com/mbriggs/grail/web"
)

func Routes(db *sql.DB) (http.Handler, error) {
	mux := http.NewServeMux()

	var key [32]byte
	rand.Read(key[:])
	alerts, err := web.NewFlashStore[string]("alerts", 5*time.Minute, key[:])
	if err != nil {
		return nil, err
	}
	root := web.NewRoutes(mux)
	setup := FirstRuns{ApplicationController: ApplicationController{DB: db, Heading: "Set up Campfire", Paths: "/first_run"}, Alerts: alerts}
	first := web.Page("first_runs/show", (*FirstRuns).Show)
	setup.Views = loadViews(first)
	root.Resource("first_run", web.BindActions(setup, web.Methods[*FirstRuns]{Show: first.Run, Create: (*FirstRuns).Create}, htmlOnly))
	rooms := Rooms{ApplicationController{DB: db, Heading: "Campfire", Paths: "/rooms"}}
	room := web.Page("rooms/show", (*Rooms).Show)
	rooms.Views = loadViews(room)
	actions := web.BindActions(rooms, web.Methods[*Rooms]{Show: room.Run, Index: (*Rooms).Welcome}, htmlOnly)
	root.Resources("rooms", "id", actions)
	mux.HandleFunc("GET /{$}", actions.Index)

	sessions, resets, authErr := authenticationActions(db)
	if authErr != nil {
		return nil, authErr
	}
	root.Resource("session", sessions)
	if resets != nil {
		mux.HandleFunc("GET /passwords/new", resets.New)
		mux.HandleFunc("POST /passwords", resets.Create)
		mux.HandleFunc("GET /passwords/{token}/edit", resets.Edit)
		mux.HandleFunc("PATCH /passwords/{token}", resets.Update)
	}
	// grail:resources
	return web.FormProtection{SessionCookie: sessionCookie, MaxBytes: (1 << 20) + (64 << 10)}.Handler(web.RequestIDs(web.ReportErrors(mux))), nil
}

func ServerHandler(db *sql.DB, trusted string) (http.Handler, error) {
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
	return root, nil
}
