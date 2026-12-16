package web

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

const newResetPath = "/session/password_resets/new"

func (a *app) newPasswordReset(w http.ResponseWriter, r *http.Request) {
	configured, err := chat.Configured(r.Context(), a.db)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if !configured {
		http.Redirect(w, r, "/first_run", http.StatusFound)
		return
	}
	renderAccount(w, r, http.StatusOK, requestResetView, resetAlert.take(w, r))
}

func resetNotice(w http.ResponseWriter, r *http.Request, code string) {
	resetAlert.set(w, r, code)
	http.Redirect(w, r, newResetPath, http.StatusFound)
}

// Creation and redemption share one IP budget. Delivery also has a
// recipient budget, including requests from different IPs.
func (a *app) allowReset(w http.ResponseWriter, r *http.Request, email string) bool {
	ip := web.RateLimit{Scope: "reset/ip", Max: 10, Within: 3 * time.Minute}
	ok, err := ip.Allow(r.Context(), a.counts, web.RemoteIP(r))
	if ok && err == nil && email != "" {
		address := web.RateLimit{Scope: "reset/email", Max: 3, Within: 15 * time.Minute}
		ok, err = address.Allow(r.Context(), a.counts, email)
	}
	if err != nil {
		web.Failure(w, r, err)
		return false
	}
	if !ok {
		resetNotice(w, r, "limited")
	}
	return ok
}

func (a *app) requestPasswordReset(w http.ResponseWriter, r *http.Request) {
	email, ok := chat.Recipient(r.PostForm.Get("email_address"))
	if invalidScalars(r, "email_address") || !ok {
		http.Error(w, "Expected an email address.", http.StatusBadRequest)
		return
	}
	if !a.allowReset(w, r, email) {
		return
	}
	if err := chat.RequestPasswordReset(r.Context(), a.db, email); err != nil {
		web.Failure(w, r, err)
		return
	}
	resetNotice(w, r, "reset_sent")
}

func (a *app) showPasswordReset(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, err := chat.PasswordResetOwner(r.Context(), a.db, r.PathValue("token"))
	switch {
	case errors.Is(err, chat.ErrReset):
		resetNotice(w, r, "expired")
	case err != nil:
		web.Failure(w, r, err)
	default:
		renderAccount(w, r, http.StatusOK, resetPasswordView, struct{}{})
	}
}

func (a *app) resetPassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !a.allowReset(w, r, "") {
		return
	}
	password := r.PostForm.Get("password")
	if invalidScalars(r, "password") || strings.TrimSpace(password) == "" || len(password) > 72 {
		http.Error(w, "Expected a nonblank password of at most 72 bytes.", http.StatusBadRequest)
		return
	}
	rotation, err := chat.ResetPassword(r.Context(), a.db, r.PathValue("token"), password, device(r))
	switch {
	case report.Single(err) && errors.Is(err, chat.ErrReset):
		resetNotice(w, r, "expired")
	case err != nil:
		web.Failure(w, r, err)
	default:
		a.disconnectSessions(r.Context(), rotation.Revoked, true)
		target := a.startSession(w, r, rotation.Token)
		if err := web.Redirect(w, r, target, http.StatusFound); err != nil {
			web.Failure(w, r, err)
		}
	}
}
