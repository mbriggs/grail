// Package web serves Campfire's browser endpoints.
package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"html/template"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

//go:embed assets/* templates/*.html templates/*.html.grail templates/layouts/*.html.grail
var files embed.FS

// Sanitized text and viewer-independent articles share one LRU budget.
// Text keys are decimal IDs. Article keys contain two SHA-256 digests.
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

// The legacy pages and typed layouts share one static set of asset tags.
var pages = template.Must(web.Templates().ParseFS(files, "templates/*.html", "templates/layouts/_assets.html.grail"))

type app struct {
	shutdown    <-chan struct{}
	origin      string
	cable       *cable.Hub
	remote      *cable.Listener
	streams     *signed.Verifier[string]
	links       *signed.Verifier[string]
	changes     *messageRenderer
	db          *pgxpool.Pool
	invitations chat.Invitations
	counts      cache.Postgres
}

// Embedded files have no modification time. Revalidate stable URLs against
// the exact bytes from this deployment, including CSS and script changes.
func assets(source fs.FS) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !fs.ValidPath(name) || name == "." || strings.Contains(name, "/") {
			http.NotFound(w, r)
			return
		}
		body, err := fs.ReadFile(source, "assets/"+name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		web.ServePrivate(w, r, mime.TypeByExtension(path.Ext(name)), body)
	}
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
	a := app{streams: c.Streams, links: linkVerifier(c.Streams), origin: c.Origin, cable: c.Cable, db: db, invitations: chat.Invitations{DB: db, MailDisabled: c.MailDisabled}, counts: cache.Postgres{DB: db}}
	mux := http.NewServeMux()
	root := http.NewServeMux()
	handler := &Handler{Handler: root}
	root.HandleFunc("GET /assets/{name}", assets(files))
	routes := web.NewRoutes(mux)
	routes.Resource("first_run", web.Actions{Show: a.setup, Create: a.setup})
	account := routes.Resource("account", web.Actions{
		Edit: a.authenticated(a.invite), Update: a.authenticated(a.settings),
	})
	mux.HandleFunc("GET /autocompletable/users", a.authenticated(a.suggestPeople))
	mux.HandleFunc("GET /autocompletable/users.json", a.authenticated(a.suggestPeople))
	mux.HandleFunc("GET /autocompletable/custom_emojis", a.authenticated(a.suggestEmoji))
	account.Resources("custom_emojis", "id", web.Actions{
		Index: a.authenticated(a.emojiIndex), Create: a.authenticated(a.emojiIndex),
		Show: a.authenticated(a.emojiImage), Destroy: a.authenticated(a.removeEmoji),
	})
	account.Resource("join_code", web.Actions{Create: a.authenticated(a.resetCode)})
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" /join/{code}", a.guest(a.join))
		mux.HandleFunc(method+" /join/{code}/email_verification", a.guest(a.verify))
	}
	session := routes.Resource("session", web.Actions{
		New: a.newSession, Create: a.signIn, Destroy: a.authenticated(a.signOut),
	})
	if !c.MailDisabled {
		session.Resources("password_resets", "token", web.Actions{
			New: a.newPasswordReset, Create: a.requestPasswordReset,
			Show: a.showPasswordReset, Update: a.resetPassword,
		})
	}
	mux.HandleFunc("GET /{$}", a.authenticated(a.home))
	searches := routes.Resources("searches", "id", web.Actions{
		Index: a.authenticated(a.searches), Create: a.authenticated(a.saveSearch),
	})
	searches.Collection("DELETE", "clear", a.authenticated(a.clearSearches))
	if a.cable != nil {
		streams, stop := context.WithCancel(context.Background())
		handler.stopStreams = stop
		a.shutdown = streams.Done()
		a.changes = &messageRenderer{db: db, links: a.links}
		a.remote = cable.Stream{Source: cable.Postgres{DB: db}, Hub: a.cable, PollInterval: 5 * time.Second}.Shared()
		handler.sockets = &actioncable.Server{Origin: a.origin, Connect: a.connectCable}
		root.Handle("GET /cable", handler.sockets)
	}
	routes.Scope("users/{user}").Resource("profile", web.Actions{
		Show: a.authenticated(a.profile), Update: a.authenticated(a.updateProfile),
	})
	mux.HandleFunc("GET /users/{user}/avatar", a.authenticated(a.avatar))
	mux.HandleFunc("DELETE /users/me/avatar", a.authenticated(a.removeAvatar))
	forms := web.FormProtection{MaxBytes: maxFormBytes, SessionCookie: "session_token"}
	root.Handle("/", forms.Handler(limitUploads(web.ReportErrors(a.withRooms(mux)))))
	return handler
}

func (a *app) withRooms(mux *http.ServeMux) http.Handler {
	routes := web.NewRoutes(mux)
	rooms := routes.Resources("rooms", "id", web.Actions{
		Index: a.authenticated(a.roomIndex), Show: a.authenticated(a.room),
		Destroy: a.authenticated(a.removeRoom(false)),
	})
	messages := rooms.Resources("messages", "message", web.Actions{
		Index: a.inRoom(a.timeline), Create: a.inRoom(a.createMessage),
		Show: a.onMessage(a.showMessage), Edit: a.onMessage(a.editMessage),
		Update: a.onMessage(a.updateMessage), Destroy: a.onMessage(a.destroyMessage),
	})
	messages.Resources("boosts", "boost", web.Actions{
		Create: a.onMessage(a.createBoost), Destroy: a.onMessage(a.destroyBoost),
	})
	messages.Resource("attachment", web.Actions{Show: a.onMessage(a.file(false))})
	messages.Resource("preview", web.Actions{Show: a.onMessage(a.file(true))})
	rooms.Member("POST", "read", a.inRoom(a.read))
	rooms.Member("GET", "{anchor}", a.authenticated(a.atMessage))
	rooms.Resource("involvement", web.Actions{
		Show: a.inRoom(a.showInvolvement), Update: a.inRoom(a.updateInvolvement),
	})
	if a.cable != nil {
		rooms.Member("GET", "events", a.authenticated(a.events))
	}
	// Journey gives nested messages precedence over room namespaces at
	// /rooms/opens/messages. Go rejects the two patterns on one mux.
	fallback := http.NewServeMux()
	admin := web.NewRoutes(fallback).Scope("rooms")
	for _, kind := range []string{"open", "closed", "direct"} {
		form := a.authenticated(a.roomForm(kind))
		actions := web.Actions{New: form, Create: form, Edit: form}
		if kind == "direct" {
			actions.Destroy = a.authenticated(a.removeRoom(true))
		} else {
			actions.Show = a.authenticated(a.sharedRoom)
			actions.Update = form
		}
		admin.Resources(kind+"s", "id", actions)
	}

	return withRoomRoutes(mux, fallback)
}

// ServeMux splits the path before unescaping each wildcard. Use the
// same segment boundary here so an encoded slash cannot start an anchor.
func messageAnchor(u *url.URL) bool {
	path := u.EscapedPath()
	last, err := url.PathUnescape(path[strings.LastIndexByte(path, '/')+1:])
	return err == nil && len(last) > 1 && last[0] == '@'
}

// A methodless /rooms/ catch-all masks ServeMux's method checks. Match
// both sets of patterns before deciding whether a path exists.
func withRoomRoutes(primary, admin *http.ServeMux) http.Handler {
	match := func(r *http.Request) *http.ServeMux {
		if _, pattern := primary.Handler(r); pattern != "" {
			if !strings.HasSuffix(pattern, "/{anchor}") || messageAnchor(r.URL) {
				return primary
			}
		}
		if _, pattern := admin.Handler(r); pattern == "" {
			return nil
		}
		return admin
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/rooms/") {
			primary.ServeHTTP(w, r)
			return
		}
		if mux := match(r); mux != nil {
			mux.ServeHTTP(w, r)
			return
		}
		var allow []string
		probe := *r
		for _, method := range []string{"DELETE", "GET", "HEAD", "PATCH", "POST", "PUT"} {
			probe.Method = method
			if match(&probe) != nil {
				allow = append(allow, method)
			}
		}
		if len(allow) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Allow", strings.Join(allow, ", "))
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	})
}

type page struct {
	SearchPeople  bool
	Options       []personOption
	RestrictEmoji bool
	Emojis        []chat.Emoji
	EmojiTokens   map[int64]string
	Notifications chat.RoomNotifications
	RoomForm      web.Form[chat.Room]
	Recent        []chat.Search
	Stream        string
	DraftScope    string
	conversation
	Token, Alert, Email, Name              string
	Room                                   chat.Room
	Rooms                                  []chat.Room
	People                                 []chat.Person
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
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	out.WriteTo(w)
}

func cookie(w web.HeaderWriter, r *http.Request, name, value string, age int) {
	cookie := &http.Cookie{Name: web.HostCookieName(r, name), Value: value, MaxAge: age, Path: "/", SameSite: http.SameSiteLaxMode, HttpOnly: true, Secure: web.IsHTTPS(r)}
	if value := cookie.String(); value != "" {
		w.Header().Add("Set-Cookie", value)
	}
}
