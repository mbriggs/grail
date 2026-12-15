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
	c, err := r.Cookie(web.HostCookieName(r, "session_token"))
	if err != nil {
		a.requestLogin(w, r)
		return chat.Session{}, false
	}
	s, err := chat.Resume(r.Context(), a.db, c.Value, device(r))
	if report.Single(err) && errors.Is(err, chat.ErrUnauthorized) {
		web.ResetCSRF(w, r)
		cookie(w, r, "session_token", "", -1)
		a.requestLogin(w, r)
		return chat.Session{}, false
	}
	if err != nil {
		web.Failure(w, r, err)
		return chat.Session{}, false
	}
	return s, true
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

func clearReturn(w http.ResponseWriter, r *http.Request) {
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

func (a *app) newSession(w http.ResponseWriter, r *http.Request) {
	configured, err := chat.Configured(r.Context(), a.db)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if !configured {
		http.Redirect(w, r, "/first_run", 302)
		return
	}
	page{MailDisabled: a.invitations.MailDisabled, Email: r.URL.Query().Get("email_address")}.render(w, r, "login", 200)
}

func signedIn(w http.ResponseWriter, r *http.Request, token string) {
	setSession(w, r, token)
	http.Redirect(w, r, "/", 302)
}

func setSession(w http.ResponseWriter, r *http.Request, token string) {
	clearReturn(w, r)
	web.ResetCSRF(w, r)
	cookie(w, r, "session_token", token, 20*365*24*3600)
}

func (a *app) signOut(w http.ResponseWriter, r *http.Request, s chat.Session) {
	if _, err := chat.Sessions.Destroy(r.Context(), a.db, s.ID); err != nil {
		web.Failure(w, r, err)
		return
	}
	a.disconnectSessions(r.Context(), []int64{s.ID}, false)
	clearReturn(w, r)
	web.ResetCSRF(w, r)
	cookie(w, r, "session_token", "", -1)
	http.Redirect(w, r, "/", 302)
}

func (a *app) signIn(w http.ResponseWriter, r *http.Request) {
	if invalidScalars(r, "email_address", "password") {
		http.Error(w, "Invalid sign-in.", http.StatusBadRequest)
		return
	}
	email := r.PostForm.Get("email_address")
	rejected := page{MailDisabled: a.invitations.MailDisabled, Email: email, Alert: "Too many requests or unauthorized."}
	d := device(r)
	limit := web.RateLimit{Scope: "login", Max: 10, Within: 3 * time.Minute}
	allowed, err := limit.Allow(r.Context(), a.counts, d.IP)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if !allowed {
		rejected.render(w, r, "login", 429)
		return
	}
	token, err := chat.SignIn(r.Context(), a.db, email, r.PostForm.Get("password"), d)
	if report.Single(err) && errors.Is(err, chat.ErrUnauthorized) {
		rejected.render(w, r, "login", 401)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	a.finishLogin(w, r, token)
}

func (a *app) finishLogin(w http.ResponseWriter, r *http.Request, token string) {
	target := a.returnPath(r)
	setSession(w, r, token)
	if err := web.Redirect(w, r, target, http.StatusFound); err != nil {
		web.Failure(w, r, err)
	}
}

// A cable outage must never roll back session revocation. Share a single
// timeout across all devices, which also periodically recheck authorization.
func (a *app) disconnectSessions(parent context.Context, ids []int64, reconnect bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), time.Second)
	defer cancel()
	for _, id := range ids {
		if err := sessionID(id).Disconnect(ctx, cable.Postgres{DB: a.db}, reconnect); err != nil {
			slog.Warn("could not disconnect revoked session", "error", err)
			if ctx.Err() != nil {
				return
			}
		}
	}
}
