package web

import (
	"crypto/rand"
	"database/sql"
	"embed"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

//go:embed assets/*
var assets embed.FS

type Application struct {
	http.Handler
	Sockets *actioncable.Server
}

func routes(mux *http.ServeMux, base ApplicationController, names *signed.Verifier[int64], passwords domain.Passwords) {
	root := web.NewRoutes(mux)
	registration := Registration{ApplicationController: base}
	invited := Invited{registration}
	root.Resource("first_run", FirstRuns{registration}.actions())
	join := root.Resource("join/{code}", Users{invited}.actions())
	join.Resource("email_verification", EmailVerifications{invited}.actions())

	session := root.Resource("session", Sessions{base}.actions())
	if base.Invites.Enabled() {
		session.Resources("password_resets", "token", PasswordResets{base, passwords}.actions())
	}

	me := root.Scope("users/me")
	me.Resource("sidebar", Sidebars{base}.actions())
	me.Resource("profile", Profiles{base}.actions())
	me.Resource("avatar", Avatars{base}.actions())

	account := Account{base}.actions()
	settings := root.Resource("account", web.Actions{Edit: account.Edit, Update: account.Update})
	settings.Resource("join_code", web.Actions{Create: account.Create})

	rooms := Rooms{base, names}.actions()
	mux.HandleFunc("GET /{$}", rooms.Index)
	root.Resources("rooms", "room", rooms).Resources("messages", "id", Messages{ApplicationController: base}.actions())
	// Journey checks nested messages before the overlapping room namespaces.
	fallback := http.NewServeMux()
	shared := web.NewRoutes(fallback).Scope("rooms")
	register := func(path, kind string) {
		shared.Resources(path, "id", RoomForms{base, kind}.actions("/rooms/"+path))
	}
	register("opens", domain.Open)
	register("closeds", domain.Closed)
	register("directs", domain.Direct)
	mux.Handle("/", fallback)
	fallback.HandleFunc("/", miss(mux, fallback))
	// grail:resources
}

func Routes(db *sql.DB) (*Application, error) {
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
	secret := os.Getenv("RESET_KEY")
	invites, err := domain.NewInvitationsByMail(secret)
	if err != nil {
		return nil, err
	}
	base := ApplicationController{DB: db, Alerts: alerts, Invites: invites, Limits: cache.NewMemoryCounters(1 << 20)}
	mux := http.NewServeMux()
	var passwords domain.Passwords
	if invites.Enabled() {
		passwords, err = domain.NewPasswords(secret)
		if err != nil {
			return nil, err
		}
	}
	routes(mux, base, names, passwords)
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

// The catch-all hides ServeMux's implicit 405. Check this application's
// resource verbs only on a miss, preserving HEAD and both sets of routes.
func miss(trees ...*http.ServeMux) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var allow []string
		probe := *r
		for _, method := range []string{"DELETE", "GET", "HEAD", "PATCH", "POST", "PUT"} {
			probe.Method = method
			for _, tree := range trees {
				if _, pattern := tree.Handler(&probe); pattern != "" && pattern != "/" {
					allow = append(allow, method)
					break
				}
			}
		}
		if len(allow) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Allow", strings.Join(allow, ", "))
		http.Error(w, http.StatusText(405), 405)
	}
}
