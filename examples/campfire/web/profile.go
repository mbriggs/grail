package web

import (
	"errors"
	"net/http"
	"time"

	"grail/examples/campfire/chat"
	"grail/model"
	"grail/web"
)

const profilePath = "/users/me/profile"

// Like Campfire's Current.user, the session alone determines whose profile
// this is, even when a URL specifies another user.
func (a *app) profile(w http.ResponseWriter, r *http.Request, s chat.Session) {
	p := page{Alert: alerts.Take(w, r)}
	p.Viewer = *s.User
	rooms, err := s.User.AccessibleRooms().Order(chat.Rooms.Name.Lower().Asc()).All(r.Context(), a.db)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p.Rooms = rooms
	p.render(w, r, "profile", http.StatusOK)
}

func profileInput(r *http.Request) (chat.Profile, error) {
	for _, key := range []string{"user[name]", "user[bio]", "user[email_address]", "user[password]", "user[password_challenge]"} {
		if len(r.PostForm[key]) > 1 {
			return chat.Profile{}, errors.New("repeated profile field")
		}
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
			alerts.Set(w, r, "limited")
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
		alerts.Set(w, r, "taken")
	case errors.As(err, &issues):
		for issue := range issues.All() {
			code := issue.Field
			if code == "password_challenge" {
				code = "challenge"
				if input.Challenge != "" {
					code = "wrong"
				}
			}
			alerts.Set(w, r, code)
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
		alerts.Set(w, r, "saved")
	}
	http.Redirect(w, r, profilePath, http.StatusFound)
}
