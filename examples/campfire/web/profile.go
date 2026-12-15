package web

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

const profilePath = "/users/me/profile"

type profileController struct {
	web.Controller
	document
	app   *app
	user  *chat.User
	Alert string
}

type profileData struct {
	Viewer chat.User
	roomList
}

// Only the session determines whose profile is visible.
func (c *profileController) Profile(ctx context.Context) (profileData, error) {
	rooms, err := c.user.RoomList(ctx, c.app.db)
	if err != nil {
		return profileData{}, err
	}
	return profileRooms(*c.user, rooms), nil
}

func profileRooms(viewer chat.User, rooms []chat.Room) profileData {
	return profileData{viewer, groupRooms(rooms, 0, nil)}
}

func (c *profileController) Token() string { return web.Token(c.Request) }

var profileAction = web.Page("profile", (*profileController).Profile)
var profileViews = mustViews(web.LoadViews(profileTemplates(), profileAction))

func profileTemplates() fs.FS {
	root, err := fs.Sub(files, "templates")
	if err != nil {
		panic(err)
	}
	return root
}

func (c *profileController) showProfile(ctx context.Context) (web.Response, error) {
	page, err := profileAction.Run(c, ctx)
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error {
		c.Alert = profileAlert.take(w, c.Request)
		return page(w)
	}, nil
}

func (a *app) profile(w http.ResponseWriter, r *http.Request, s chat.Session) {
	c := profileController{app: a, user: s.User}
	c.Views = profileViews
	if err := web.Dispatch(w, r, c, (*profileController).showProfile); err != nil {
		web.Failure(w, r, err)
	}
}

func profileInput(r *http.Request) (chat.Profile, error) {
	if invalidScalars(r, "user[name]", "user[bio]", "user[email_address]", "user[password]", "user[password_challenge]") {
		return chat.Profile{}, errors.New("invalid profile field")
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
	case err != nil && !report.Single(err):
		web.Failure(w, r, err)
		return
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

func (a *app) removeAvatar(w http.ResponseWriter, r *http.Request, s chat.Session) {
	err := s.RemoveAvatar(r.Context(), a.db)
	if report.Single(err) && errors.Is(err, chat.ErrUnauthorized) {
		http.Redirect(w, r, "/session/new", http.StatusFound)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	http.Redirect(w, r, profilePath, http.StatusFound)
}
