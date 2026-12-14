package web

import (
	"errors"
	"io"
	"net/http"
	"net/url"

	"grail/examples/campfire/chat"
	"grail/model"
	"grail/web"
)

// Only fixed validation codes cross the redirect. The browser never stores
// submitted credentials or arbitrary error text.
func (a *app) setup(w http.ResponseWriter, r *http.Request) {
	configured, err := chat.Configured(r.Context(), a.db)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if configured {
		http.Redirect(w, r, "/", 302)
		return
	}

	if r.Method != "POST" {
		page{Alert: setupAlert.take(w, r)}.render(w, r, "setup", 200)
		return
	}
	input, err := registration(r)
	if err != nil {
		http.Error(w, "Invalid registration.", 400)
		return
	}
	token, err := chat.FirstRun(r.Context(), a.db, input, device(r))
	switch {
	case errors.Is(err, chat.ErrConfigured):
		http.Redirect(w, r, "/", 302)
	case rejected(w, r, err, setupAlert):
		http.Redirect(w, r, "/first_run", 302)
	case err != nil:
		web.Failure(w, r, err)
	default:
		signedIn(w, r, token)
	}
}

// A tab opening another screen must not consume this redirect's notice.
// Names are fixed so neither invitation tokens nor user IDs enter cookie names.
type alertCookie string

const (
	setupAlert   alertCookie = "setup_alert"
	accountAlert alertCookie = "account_alert"
	joinAlert    alertCookie = "join_alert"
	verifyAlert  alertCookie = "verify_alert"
	resetAlert   alertCookie = "reset_alert"
	profileAlert alertCookie = "profile_alert"
)

func (a alertCookie) set(w http.ResponseWriter, r *http.Request, code string) {
	if _, ok := alerts[code]; ok {
		cookie(w, r, string(a), code, 60)
	}
}

func (a alertCookie) take(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(web.HostCookieName(r, string(a)))
	if err != nil || r.Method != http.MethodGet {
		return ""
	}
	cookie(w, r, string(a), "", -1)
	return alerts[c.Value]
}

var alerts = map[string]string{
	"reset_sent":    "Check your email for a link to choose a new password.",
	"challenge":     "Enter your current password to change your email address or password.",
	"wrong":         "That isn't your current password.",
	"bio":           "Bio is invalid.",
	"taken":         "That email address is already registered.",
	"name":          "Enter a name.",
	"email_address": "Enter a valid email address.",
	"password":      "Use a password of 1 to 72 bytes.",
	"avatar":        "Avatar is too large or can't be read",
	"expired":       "That link has expired. Ask for a new one.",
	"sent":          "Check your email for a link to finish signing up.",
	"invalid":       "Enter an email address like name@example.com.",
	"limited":       "Too many requests. Try again in a few minutes.",
	"changed":       "The previous invitation link no longer works.",
	"saved":         "Settings saved.",
}

func rejected(w http.ResponseWriter, r *http.Request, err error, destination alertCookie) bool {
	var invalid model.Errors[chat.Registration]
	if !errors.As(err, &invalid) {
		return false
	}
	for _, field := range []string{"name", "email_address", "password", "avatar"} {
		if invalid.First(field) != "" {
			destination.set(w, r, field)
			return true
		}
	}
	return false
}

func repeated(values url.Values, fields ...string) bool {
	for _, field := range fields {
		if len(values[field]) > 1 {
			return true
		}
	}
	return false
}

func registration(r *http.Request) (chat.Registration, error) {
	if repeated(r.PostForm, "user[name]", "user[email_address]", "user[password]") {
		return chat.Registration{}, errors.New("repeated registration field")
	}
	input := chat.Registration{
		Name:         r.PostForm.Get("user[name]"),
		EmailAddress: r.PostForm.Get("user[email_address]"),
		Password:     r.PostForm.Get("user[password]"),
	}
	var err error
	input.Avatar, err = uploadedAvatar(r)
	return input, err
}

func uploadedAvatar(r *http.Request) ([]byte, error) {
	if r.MultipartForm == nil {
		return nil, nil
	}
	if len(r.MultipartForm.File["user[avatar]"]) > 1 {
		return nil, errors.New("repeated avatar")
	}
	f, _, err := r.FormFile("user[avatar]")
	if errors.Is(err, http.ErrMissingFile) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
