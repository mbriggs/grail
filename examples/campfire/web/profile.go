package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"grail/examples/campfire/chat"
	"grail/internal/dispatch"
	"grail/model"
	"grail/web"
)

const profilePath = "/users/me/profile"

type profileController struct {
	dispatch.Controller
	app  *app
	user *chat.User
}

type profileData struct {
	Viewer chat.User
	Rooms  []chat.Room
}

// Only the session determines whose profile is visible.
func (c *profileController) Profile(ctx context.Context) (profileData, error) {
	rooms, err := c.user.RoomList(ctx, c.app.db)
	return profileData{Viewer: *c.user, Rooms: rooms}, err
}

func (c *profileController) render(w http.ResponseWriter, name string, data profileData) error {
	p := struct {
		profileData
		Alert, Token string
	}{data, profileAlert.take(w, c.Request), web.Token(c.Request)}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return pages.ExecuteTemplate(w, name, &p)
}

var profileAction = dispatch.Must(dispatch.Implicit("Profile", pages, (*profileController).render))

func (a *app) profile(w http.ResponseWriter, r *http.Request, s chat.Session) {
	if err := dispatch.Run(w, r, profileController{app: a, user: s.User}, profileAction); err != nil {
		web.Failure(w, r, err)
	}
}

func profileInput(r *http.Request) (chat.Profile, error) {
	if repeated(r.PostForm, "user[name]", "user[bio]", "user[email_address]", "user[password]", "user[password_challenge]") {
		return chat.Profile{}, errors.New("repeated profile field")
	}
	optional := func(key string) *string {
		if values := r.PostForm[key]; len(values) != 0 {
			return &values[0]
		}
		return nil
	}
	input := chat.Profile{
		Name: optional("user[name]"), Bio: optional("user[bio]"),
		EmailAddress: optional("user[email_address]"),
		Password:     r.PostForm.Get("user[password]"), Challenge: r.PostForm.Get("user[password_challenge]"),
	}
	var err error
	input.Avatar, err = uploadedAvatar(r)
	if input.Name == nil && input.EmailAddress == nil && input.Bio == nil && !r.PostForm.Has("user[password]") && input.Avatar == nil {
		return input, errors.New("missing profile fields")
	}
	return input, err
}

func (a *app) updateProfile(w http.ResponseWriter, r *http.Request, s chat.Session) {
	input, err := profileInput(r)
	if err != nil {
		http.Error(w, "Invalid profile parameters.", http.StatusBadRequest)
		return
	}
	d := device(r)
	if input.Challenge != "" {
		limit := web.RateLimit{Scope: "profile", Max: 10, Within: 3 * time.Minute}
		ok, err := limit.Allow(r.Context(), a.counts, d.IP)
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		if !ok {
			profileAlert.set(w, r, "limited")
			http.Redirect(w, r, profilePath, http.StatusFound)
			return
		}
	}
	rotation, err := input.Save(r.Context(), a.db, s, d)
	var issues model.Errors[chat.User]
	switch {
	case errors.Is(err, chat.ErrUnauthorized):
		http.Redirect(w, r, "/session/new", http.StatusFound)
		return
	case errors.Is(err, chat.ErrRegistered):
		profileAlert.set(w, r, "taken")
	case errors.As(err, &issues):
		for issue := range issues.All() {
			code := issue.Field
			if code == "password_challenge" {
				code = "challenge"
				if input.Challenge != "" {
					code = "wrong"
				}
			}
			profileAlert.set(w, r, code)
			break
		}
	case err != nil:
		web.Failure(w, r, err)
		return
	default:
		if rotation.Token != "" {
			setSession(w, r, rotation.Token)
			a.disconnectSessions(r.Context(), rotation.Revoked, true)
		}
		profileAlert.set(w, r, "saved")
	}
	http.Redirect(w, r, profilePath, http.StatusFound)
}
