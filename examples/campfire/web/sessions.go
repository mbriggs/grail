package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"grail/cable"
	"grail/examples/campfire/chat"
	"grail/web"
)

func device(r *http.Request) chat.Device {
	return chat.Device{IP: web.RemoteIP(r), UserAgent: strings.ToValidUTF8(strings.ReplaceAll(r.UserAgent(), "\x00", ""), "�")}
}

func (a *app) authenticated(next func(http.ResponseWriter, *http.Request, chat.Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(web.HostCookieName(r, "session_token"))
		if err != nil {
			http.Redirect(w, r, "/session/new", 302)
			return
		}
		s, err := chat.Resume(r.Context(), a.db, c.Value, device(r))
		if errors.Is(err, chat.ErrUnauthorized) {
			web.ResetCSRF(w, r)
			cookie(w, r, "session_token", "", -1)
			http.Redirect(w, r, "/session/new", 302)
			return
		}
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		next(w, r, s)
	}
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
	web.ResetCSRF(w, r)
	cookie(w, r, "session_token", token, 20*365*24*3600)
}

func (a *app) signOut(w http.ResponseWriter, r *http.Request, s chat.Session) {
	if _, err := chat.Sessions.Destroy(r.Context(), a.db, s.ID); err != nil {
		web.Failure(w, r, err)
		return
	}
	a.disconnectSessions(r.Context(), []int64{s.ID}, false)
	web.ResetCSRF(w, r)
	cookie(w, r, "session_token", "", -1)
	http.Redirect(w, r, "/", 302)
}

func (a *app) signIn(w http.ResponseWriter, r *http.Request) {
	if repeated(r.PostForm, "email_address", "password") {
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
	if errors.Is(err, chat.ErrUnauthorized) {
		rejected.render(w, r, "login", 401)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	signedIn(w, r, token)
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
