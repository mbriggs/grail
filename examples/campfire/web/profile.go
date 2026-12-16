package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

const profilePath = "/users/me/profile"

type profileController struct {
	ApplicationController
	Alert string
}

type profileData struct {
	Viewer chat.User
	roomList
}

// Only the session determines whose profile is visible.
func (c *profileController) Profile(ctx context.Context) (profileData, error) {
	rooms, err := c.session.User.RoomList(ctx, c.app.db)
	if err != nil {
		return profileData{}, err
	}
	c.Alert = profileAlert.take(c, c.Request)
	return profileRooms(*c.session.User, rooms), nil
}

func profileRooms(viewer chat.User, rooms []chat.Room) profileData {
	return profileData{viewer, groupRooms(rooms, 0, nil)}
}

var profileAction = web.Page("profile", (*profileController).Profile)
var profileViews = mustViews(web.LoadViews(viewTemplates(), profileAction))

func (a *app) profileActions() web.Actions {
	c := profileController{ApplicationController: ApplicationController{app: a}}
	c.Views = profileViews
	return web.BindActions(c, web.Methods[*profileController]{
		Show: profileAction.Run, Update: (*profileController).Update,
		Custom: map[string]func(*profileController, context.Context) (web.Response, error){"RemoveAvatar": (*profileController).RemoveAvatar},
	})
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

func (c *profileController) Update(ctx context.Context) (web.Response, error) {
	a, r, s := c.app, c.Request, c.session
	input, err := profileInput(r)
	if err != nil {
		return badRequest("Invalid profile parameters."), nil
	}
	d := device(r)
	if input.Challenge != "" {
		limit := web.RateLimit{Scope: "profile", Max: 10, Within: 3 * time.Minute}
		ok, err := limit.Allow(ctx, a.counts, d.IP)
		if err != nil {
			return nil, err
		}
		if !ok {
			profileAlert.set(c, r, "limited")
			return c.found(profilePath), nil
		}
	}
	rotation, err := input.Save(ctx, a.db, s, d)
	var issues model.Errors[chat.User]
	switch {
	case err != nil && !report.Single(err):
		return nil, err
	case errors.Is(err, chat.ErrUnauthorized):
		return c.found("/session/new"), nil
	case errors.Is(err, chat.ErrRegistered):
		profileAlert.set(c, r, "taken")
	case errors.As(err, &issues):
		for issue := range issues.All() {
			code := issue.Field
			if code == "password_challenge" {
				code = "challenge"
				if input.Challenge != "" {
					code = "wrong"
				}
			}
			profileAlert.set(c, r, code)
			break
		}
	case err != nil:
		return nil, err
	default:
		if rotation.Token != "" {
			setSession(c, r, rotation.Token)
			a.disconnectSessions(ctx, rotation.Revoked, true)
		}
		profileAlert.set(c, r, "saved")
	}
	return c.found(profilePath), nil
}

func (c *profileController) RemoveAvatar(ctx context.Context) (web.Response, error) {
	err := c.session.RemoveAvatar(ctx, c.app.db)
	if report.Single(err) && errors.Is(err, chat.ErrUnauthorized) {
		return c.found("/session/new"), nil
	}
	if err != nil {
		return nil, err
	}
	return c.found(profilePath), nil
}
