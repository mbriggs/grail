package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

func (a *app) guest(next func(http.ResponseWriter, *http.Request, chat.Account)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		signedIn, err := a.hasSession(r)
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		if signedIn {
			http.Redirect(w, r, "/", 302)
			return
		}
		account, err := a.invitations.Lookup(r.Context(), r.PathValue("code"))
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		next(w, r, account)
	}
}

func (a *app) hasSession(r *http.Request) (bool, error) {
	c, err := r.Cookie(web.HostCookieName(r, "session_token"))
	if err != nil {
		return false, nil
	}
	_, err = chat.Resume(r.Context(), a.db, c.Value, device(r))
	if errors.Is(err, chat.ErrUnauthorized) {
		return false, nil
	}
	return err == nil, err
}

func (a *app) invite(w http.ResponseWriter, r *http.Request, s chat.Session) {
	account, err := chat.Accounts.Find(r.Context(), a.db, 1)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	renderAccount(w, r, 200, inviteView, inviteData{InviteURL: a.origin + "/join/" + account.JoinCode, Admin: s.User.Administrator(), VerifyEmail: account.VerifyEmailAddresses, RestrictEmoji: account.RestrictCustomEmojiToAdministrators, RestrictRooms: account.RestrictRoomCreationToAdministrators, MailDisabled: a.invitations.MailDisabled, Alert: accountAlert.take(w, r)})
}

func (a *app) resetCode(w http.ResponseWriter, r *http.Request, s chat.Session) {
	err := chat.ResetJoinCode(r.Context(), a.db, *s.User)
	accountResult(w, r, err, "changed")
}

// Only a checked box can follow its hidden fallback. Omission leaves the
// setting unchanged, including when mail delivery is disabled.
func setting(r *http.Request, key string) (*bool, bool) {
	name := "account[settings][" + key + "]"
	if r.MultipartForm != nil && len(r.MultipartForm.File[name]) != 0 {
		return nil, false
	}
	values, present := r.PostForm[name]
	if !present {
		return nil, true
	}
	checked, err := params.Checkbox(values)
	if err != nil {
		return nil, false
	}
	return &checked, true
}

func (a *app) settings(w http.ResponseWriter, r *http.Request, s chat.Session) {
	verify, okVerify := setting(r, "verify_email_addresses")
	emoji, okEmoji := setting(r, "restrict_custom_emoji_to_administrators")
	rooms, okRooms := setting(r, "restrict_room_creation_to_administrators")
	if !okVerify || !okEmoji || !okRooms {
		http.Error(w, "Invalid setting.", http.StatusBadRequest)
		return
	}
	settings := chat.Settings{VerifyEmail: verify, RestrictEmoji: emoji, RestrictRooms: rooms}
	err := settings.Apply(r.Context(), a.db, *s.User)
	accountResult(w, r, err, "saved")
}

func accountResult(w http.ResponseWriter, r *http.Request, err error, notice string) {
	if report.Single(err) && errors.Is(err, chat.ErrForbidden) {
		http.Error(w, "Forbidden", 403)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	accountAlert.set(w, r, notice)
	http.Redirect(w, r, "/account/edit", 302)
}

func (a *app) join(w http.ResponseWriter, r *http.Request, account chat.Account) {
	path := "/join/" + account.JoinCode
	values := r.URL.Query()
	invalid := len(values["verification_token"]) > 1
	if r.Method == "POST" {
		values = r.PostForm
		invalid = invalidScalars(r, "verification_token")
	}
	if invalid {
		http.Error(w, "Invalid verification token.", http.StatusBadRequest)
		return
	}
	token := values.Get("verification_token")
	email, err := a.invitations.Address(r.Context(), account, token)
	if err != nil {
		verificationError(w, r, path, token, err)
		return
	}
	if r.Method != "POST" {
		renderAccount(w, r, 200, setupView, signupData{JoinPath: path, Name: account.Name, Email: email, VerificationToken: token, Alert: joinAlert.take(w, r)})
		return
	}
	d := device(r)
	// Verified signups already pass through the email challenge limits.
	if !a.invitations.RequiresEmail(account) {
		limit := web.RateLimit{Scope: "signup", Max: 10, Within: 3 * time.Minute}
		allowed, err := limit.Allow(r.Context(), a.counts, d.IP)
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		if !allowed {
			http.Error(w, "Too many requests.", http.StatusTooManyRequests)
			return
		}
	}
	input, err := registration(r)
	if err != nil {
		http.Error(w, "Invalid registration.", 400)
		return
	}
	session, err := a.invitations.Join(r.Context(), account.JoinCode, token, input, d)
	switch {
	case err != nil && !report.Single(err):
		web.Failure(w, r, err)
		return
	case err == nil:
		signedIn(w, r, session)
	case errors.Is(err, chat.ErrRegistered):
		if email == "" {
			email = strings.ToLower(strings.TrimSpace(input.EmailAddress))
		}
		http.Redirect(w, r, "/session/new?email_address="+url.QueryEscape(email), 302)
	case rejected(w, r, err, joinAlert):
		if email != "" {
			path += "?verification_token=" + url.QueryEscape(token)
		}
		http.Redirect(w, r, path, 302)
	default:
		verificationError(w, r, path, token, err)
	}
}

func verificationError(w http.ResponseWriter, r *http.Request, path, token string, err error) {
	if !errors.Is(err, chat.ErrVerify) {
		web.Failure(w, r, err)
		return
	}
	if token != "" {
		verifyAlert.set(w, r, "expired")
	}
	http.Redirect(w, r, path+"/email_verification", 302)
}

func (a *app) verify(w http.ResponseWriter, r *http.Request, account chat.Account) {
	path := "/join/" + account.JoinCode
	if !a.invitations.RequiresEmail(account) {
		http.Redirect(w, r, path, 302)
		return
	}
	if r.Method != "POST" {
		renderAccount(w, r, 200, verifyView, signupData{Name: account.Name, JoinPath: path, Alert: verifyAlert.take(w, r)})
		return
	}
	if invalidScalars(r, "email_address") {
		http.Error(w, "Invalid email address.", http.StatusBadRequest)
		return
	}
	notice, err := a.requestVerification(r, account.JoinCode, r.PostForm.Get("email_address"))
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	verifyAlert.set(w, r, notice)
	http.Redirect(w, r, path+"/email_verification", 302)
}

func (a *app) requestVerification(r *http.Request, code, email string) (string, error) {
	email, ok := chat.Recipient(email)
	if !ok {
		return "invalid", nil
	}
	ipLimit := web.RateLimit{Scope: "verify/ip", Max: 10, Within: 3 * time.Minute}
	addressLimit := web.RateLimit{Scope: "verify/email", Max: 3, Within: 15 * time.Minute}
	if ok, err := ipLimit.Allow(r.Context(), a.counts, device(r).IP); err != nil || !ok {
		return "limited", err
	}
	if ok, err := addressLimit.Allow(r.Context(), a.counts, email); err != nil || !ok {
		return "limited", err
	}
	return "sent", a.invitations.Request(r.Context(), code, email)
}
