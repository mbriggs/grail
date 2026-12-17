package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

func device(r *http.Request) chat.Device {
	return chat.Device{IP: web.RemoteIP(r), UserAgent: strings.ToValidUTF8(strings.ReplaceAll(r.UserAgent(), "\x00", ""), "�")}
}

func (a *app) authenticated(next func(http.ResponseWriter, *http.Request, chat.Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s, ok := a.authenticate(w, r); ok {
			next(w, r, s)
		}
	}
}

func (a *app) authenticate(w http.ResponseWriter, r *http.Request) (chat.Session, bool) {
	s, halt, err := a.resume(r)
	if halt != nil {
		err = halt(w)
	}
	if err != nil {
		web.Failure(w, r, err)
	}
	return s, halt == nil && err == nil
}

func (a *app) resume(r *http.Request) (chat.Session, web.Response, error) {
	token, err := r.Cookie(web.HostCookieName(r, "session_token"))
	if err == nil {
		s, err := chat.Resume(r.Context(), a.db, token.Value, device(r))
		if !report.Single(err) || !errors.Is(err, chat.ErrUnauthorized) {
			return s, nil, err
		}
	}
	return chat.Session{}, func(w http.ResponseWriter) error {
		if token != nil {
			web.ResetCSRF(w, r)
			cookie(w, r, "session_token", "", -1)
		}
		a.requestLogin(w, r)
		return nil
	}, nil
}

// Only a top-level navigation can replace the pending destination.
// The signed path conveys no authority. The destination checks access again.
func (a *app) requestLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Dest") == "document" && r.Header.Get("Turbo-Frame") == "" {
		target := r.URL.RequestURI()
		const lifetime = 15 * time.Minute
		var token string
		var err error
		if target != "/" && len(target) <= 2048 && web.LocalPath(target) {
			token, err = a.links.SignURL("return:"+target, time.Now().Add(lifetime))
		}
		if err == nil && token != "" && len(token) <= 3800 {
			cookie(w, r, "return_to", token, int(lifetime/time.Second))
		} else {
			clearReturn(w, r)
		}
	}
	http.Redirect(w, r, "/session/new", http.StatusFound)
}

func clearReturn(w web.HeaderWriter, r *http.Request) {
	if _, err := r.Cookie(web.HostCookieName(r, "return_to")); err == nil {
		cookie(w, r, "return_to", "", -1)
	}
}

func (a *app) returnPath(r *http.Request) string {
	if c, err := r.Cookie(web.HostCookieName(r, "return_to")); err == nil && len(c.Value) <= 3800 {
		value, err := a.links.Verify(c.Value)
		if path, ok := strings.CutPrefix(value, "return:"); err == nil && ok && web.LocalPath(path) {
			return path
		}
	}
	return "/"
}

type sessionsController struct{ ApplicationController }

type loginData struct {
	Email, Alert string
	MailDisabled bool
}

var loginPage = web.Page("login", (*sessionsController).New)
var loginViews = mustViews(web.LoadViews(viewTemplates(), loginPage))

func (a *app) sessionActions() web.Actions {
	c := sessionsController{ApplicationController: ApplicationController{app: a}}
	c.Views = loginViews
	return web.BindActions(c, web.Methods[*sessionsController]{
		New:     loginPage.Run,
		Create:  (*sessionsController).Create,
		Destroy: (*sessionsController).Destroy,
	})
}

func (*sessionsController) Filters() web.Filters[*sessionsController] {
	return web.Filters[*sessionsController]{
		{Only: []string{"New"}, Before: (*sessionsController).ensureConfigured},
		{Skip: "session", Only: []string{"New", "Create"}},
	}
}

func (c *sessionsController) ensureConfigured(ctx context.Context) (web.Response, error) {
	configured, err := chat.Configured(ctx, c.app.db)
	if err != nil || configured {
		return nil, err
	}
	return c.Redirect("/first_run"), nil
}

func (c *sessionsController) New(context.Context) (loginData, error) {
	return loginData{MailDisabled: c.app.invitations.MailDisabled, Email: c.Request.URL.Query().Get("email_address")}, nil
}

func signedIn(w http.ResponseWriter, r *http.Request, token string) {
	setSession(w, r, token)
	http.Redirect(w, r, "/", 302)
}

func setSession(w web.HeaderWriter, r *http.Request, token string) {
	clearReturn(w, r)
	web.ResetCSRF(w, r)
	cookie(w, r, "session_token", token, 20*365*24*3600)
}

func (c *sessionsController) Destroy(ctx context.Context) (web.Response, error) {
	id := c.session.ID
	if _, err := chat.Sessions.Destroy(ctx, c.app.db, id); err != nil {
		return nil, err
	}
	c.app.disconnectSessions(ctx, []int64{id}, false)
	clearReturn(c, c.Request)
	web.ResetCSRF(c, c.Request)
	cookie(c, c.Request, "session_token", "", -1)
	return c.found("/"), nil
}

func (c *sessionsController) Create(ctx context.Context) (web.Response, error) {
	a, r := c.app, c.Request
	if invalidScalars(r, "email_address", "password") {
		return badRequest("Invalid sign-in."), nil
	}
	email := r.PostForm.Get("email_address")
	rejected := loginData{MailDisabled: a.invitations.MailDisabled, Email: email, Alert: "Too many requests or unauthorized."}
	d := device(r)
	limit := web.RateLimit{Scope: "login", Max: 10, Within: 3 * time.Minute}
	allowed, err := limit.Allow(ctx, a.counts, d.IP)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return web.Render(c, "login", rejected, 429), nil
	}
	token, err := chat.SignIn(ctx, a.db, email, r.PostForm.Get("password"), d)
	if report.Single(err) && errors.Is(err, chat.ErrUnauthorized) {
		return web.Render(c, "login", rejected, 401), nil
	}
	if err != nil {
		return nil, err
	}
	return c.found(a.startSession(c, r, token)), nil
}

func (a *app) startSession(w web.HeaderWriter, r *http.Request, token string) string {
	target := a.returnPath(r)
	setSession(w, r, token)
	return target
}

// A cable outage must never roll back session revocation. Share a single
// timeout across all devices, which also periodically recheck authorization.
func (a *app) disconnectSessions(parent context.Context, ids []int64, reconnect bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), time.Second)
	defer cancel()
	batch := make([]cable.Broadcast, 0, len(ids))
	for _, id := range ids {
		command, err := sessionID(id).DisconnectCommand(reconnect)
		if err != nil {
			slog.Warn("could not prepare session disconnect", "error", err)
			return
		}
		batch = append(batch, command)
	}
	if err := (cable.Postgres{DB: a.db}).BroadcastBatch(ctx, batch); err != nil {
		slog.Warn("could not disconnect revoked sessions", "error", err)
	}
}
