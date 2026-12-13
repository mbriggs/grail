// Package web serves Campfire's browser endpoints.
package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"html/template"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"grail/actioncable"
	"grail/cable"
	"grail/cache"
	"grail/examples/campfire/chat"
	"grail/signed"
	"grail/web"
)

//go:embed assets/* templates/*.html
var files embed.FS

// Only cache the sanitized result of parsing a specific rich text input.
// Creator names, controls, membership and CSRF fields stay request-local.
var fragments = cache.NewMemory[template.HTML](64 << 20)

func formatted(message chat.Message) template.HTML {
	if message.BodyHtml == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(message.BodyHtml))
	key := strconv.FormatInt(message.ID, 10)
	revision := fragments.WithVersion(string(sum[:]))
	if html, ok := revision.Get(key); ok {
		return html
	}
	html := message.Formatted().HTML
	revision.Set(key, html, 0)
	return html
}

var pages = template.Must(web.Templates().Funcs(template.FuncMap{"formatted": formatted, "article": article, "pageSize": func() int { return chat.PageSize }}).ParseFS(files, "templates/*.html"))

type app struct {
	shutdown    <-chan struct{}
	origin      string
	cable       *cable.Hub
	remote      *cable.Listener
	streams     *signed.Verifier[string]
	changes     *messageRenderer
	db          *pgxpool.Pool
	invitations chat.Invitations
	counts      cache.Postgres
}

func Routes(db *pgxpool.Pool) http.Handler {
	return Config{}.Routes(db)
}

// Config supplies deployment settings for the browser routes.
type Config struct {
	Origin       string
	MailDisabled bool
	Cable        *cable.Hub
	Streams      *signed.Verifier[string]
}

const Origin = "http://127.0.0.1:3001"

// Handler drains event streams and upgraded sockets on shutdown.
type Handler struct {
	http.Handler
	stopStreams context.CancelFunc
	sockets     *actioncable.Server
}

func (h *Handler) Shutdown(ctx context.Context) error {
	if h.stopStreams != nil {
		h.stopStreams()
	}
	if h.sockets == nil {
		return nil
	}
	return h.sockets.Shutdown(ctx)
}

func (c Config) Routes(db *pgxpool.Pool) *Handler {
	if c.Origin == "" {
		c.Origin = Origin
	}
	a := app{streams: c.Streams, origin: c.Origin, cable: c.Cable, db: db, invitations: chat.Invitations{DB: db, MailDisabled: c.MailDisabled}, counts: cache.Postgres{DB: db}}
	mux := http.NewServeMux()
	root := http.NewServeMux()
	handler := &Handler{Handler: root}
	root.HandleFunc("GET /assets/{name}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, files, "assets/"+r.PathValue("name"))
	})
	mux.HandleFunc("GET /first_run", a.setup)
	mux.HandleFunc("POST /first_run", a.setup)
	mux.HandleFunc("GET /account/edit", a.authenticated(a.invite))
	mux.HandleFunc("POST /account/join_code", a.authenticated(a.resetCode))
	mux.HandleFunc("PATCH /account", a.authenticated(a.settings))
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" /join/{code}", a.guest(a.join))
		mux.HandleFunc(method+" /join/{code}/email_verification", a.guest(a.verify))
	}
	mux.HandleFunc("GET /session/new", a.newSession)
	mux.HandleFunc("POST /session", a.signIn)
	mux.HandleFunc("DELETE /session", a.authenticated(a.signOut))
	mux.HandleFunc("GET /{$}", a.authenticated(a.home))
	// Campfire declares nested messages before the room namespaces.
	// Separate muxes preserve that precedence when both patterns match
	// /rooms/opens/messages. Go rejects those patterns in a single mux.
	mux.HandleFunc("GET /searches", a.authenticated(a.searches))
	mux.HandleFunc("POST /searches", a.authenticated(a.saveSearch))
	mux.HandleFunc("DELETE /searches/clear", a.authenticated(a.clearSearches))
	a.messageRoutes(mux)
	if a.cable != nil {
		streams, stop := context.WithCancel(context.Background())
		handler.stopStreams = stop
		a.shutdown = streams.Done()
		a.changes = &messageRenderer{db: db, cache: cache.NewMemory[string](16 << 20)}
		a.remote = cable.Stream{Source: cable.Postgres{DB: db}, Hub: a.cable, PollInterval: 5 * time.Second}.Shared()
		handler.sockets = &actioncable.Server{Origin: a.origin, Connect: a.connectCable}
		root.Handle("GET /cable", handler.sockets)
		mux.HandleFunc("GET /rooms/{id}/events", a.authenticated(a.events))
	}
	mux.HandleFunc("GET /rooms", a.authenticated(a.roomIndex))
	rooms := http.NewServeMux()
	a.roomRoutes(rooms)
	rooms.HandleFunc("GET /rooms/{id}", a.authenticated(a.room))
	rooms.HandleFunc("GET /rooms/{id}/{anchor}", a.authenticated(a.atMessage))
	rooms.HandleFunc("DELETE /rooms/{id}", a.authenticated(a.removeRoom(false)))
	mux.Handle("/rooms/", rooms)
	mux.HandleFunc("GET /users/me/avatar", a.authenticated(a.avatar))
	forms := web.FormProtection{MaxBytes: 6 << 20, SessionCookie: "session_token"}
	root.Handle("/", forms.Handler(web.ReportErrors(mux)))
	return handler
}

type page struct {
	Recent []chat.Search
	Stream string
	conversation
	Token, Alert, Email, Name              string
	Room                                   chat.Room
	Rooms                                  []chat.Room
	People                                 []chat.User
	Selected                               map[int64]bool
	CanCreate, Manage, RestrictRooms       bool
	JoinPath, VerificationToken, InviteURL string
	Admin, VerifyEmail, MailDisabled       bool
}

func (p page) render(w http.ResponseWriter, r *http.Request, name string, status int) {
	p.Token = web.Token(r)
	var out bytes.Buffer
	if err := pages.ExecuteTemplate(&out, name, &p); err != nil {
		web.Failure(w, r, err)
		return
	}
	if name == "timeline" && status == http.StatusOK {
		web.ServePrivate(w, r, "text/html; charset=utf-8", out.Bytes())
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	out.WriteTo(w)
}

func cookie(w http.ResponseWriter, r *http.Request, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: web.HostCookieName(r, name), Value: value, MaxAge: age, Path: "/", SameSite: http.SameSiteLaxMode, HttpOnly: true, Secure: web.IsHTTPS(r)})
}
