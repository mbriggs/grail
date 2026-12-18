package web

import (
	"context"
	"errors"
	"mime/multipart"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

const profilePath = "/users/me/profile"

type Profiles struct{ ApplicationController }
type profilePage struct {
	accounts.Profile
	chat.ProfileRooms
	feedback
	Transfer sharedLink
}

func (c Profiles) actions() web.Actions {
	c.Paths = "/"
	show := web.Page("profiles/show", (*Profiles).Show)
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*Profiles]{Show: show.Run, Update: (*Profiles).Update}, web.HTMLOnly)
}

func (c *Profiles) Show(ctx context.Context) (profilePage, error) {
	profile, err := c.Viewer.Profile(ctx, c.DB)
	if err != nil {
		return profilePage{}, err
	}
	c.Heading = profile.Name
	rooms, err := chat.RoomsForProfile(ctx, c.DB, c.UserID)
	if err != nil {
		return profilePage{}, err
	}
	link, err := c.transfer(ctx, c.UserID)
	if err != nil {
		return profilePage{}, err
	}
	return profilePage{Profile: profile, ProfileRooms: rooms, feedback: c.feedback(), Transfer: link}, nil
}

type photoControl struct {
	Action, Field, Label, Source, Alt, Delete, Remove string
	Logo                                              bool
}

func (p profilePage) AvatarControl() photoControl {
	control := photoControl{Action: profilePath, Field: "user[avatar]", Label: "Avatar", Source: p.AvatarPath, Alt: "Initials"}
	if p.Avatar {
		control.Alt = "Your avatar"
		control.Delete = "/users/me/avatar"
		control.Remove = "Remove avatar"
	}
	return control
}

type profileInput struct {
	accounts.ProfileEdit
	Photo *multipart.FileHeader `db:"avatar"`
}

var profileFields = userFields[profileInput]("name", "email_address", "bio", "password", "password_challenge")

func (c *Profiles) Update(ctx context.Context) (web.Response, error) {
	input, err := web.Permitted(c.Request, profileFields)
	if err != nil {
		return web.Head(400), nil
	}
	edit := input.ProfileEdit
	if edit.Challenge != "" {
		ok, err := c.allowAttempt(ctx, "profile")
		if err != nil {
			return nil, err
		}
		if !ok {
			return c.redirectAlert(profilePath, "Too many attempts. Try again in a few minutes.")
		}
	}
	if response, err := c.avatar(input.Photo, &edit.Avatar, profilePath); response != nil || err != nil {
		return response, err
	}
	token, err := accounts.UpdateProfile(ctx, c.DB, c.UserID, sessionCookie.Token(c.Request), edit)
	if err != nil {
		return c.rejected(edit, err)
	}
	notice := "✓"
	if edit.Avatar != nil {
		notice = "It may take up to 30 minutes to change everywhere."
	}
	if token != "" {
		if err := sessionCookie.Set(c, c.Request, token); err != nil {
			return nil, err
		}
	}
	return c.redirectNotice(profilePath, notice)
}

func (c *Profiles) rejected(edit accounts.ProfileEdit, err error) (web.Response, error) {
	if !report.Single(err) {
		return nil, err
	}
	switch {
	case errors.Is(err, accounts.ErrUnauthorized):
		return web.RedirectTo("/session/new", 302), nil
	case errors.Is(err, accounts.ErrChallenge) && edit.Challenge == "":
		return c.redirectAlert(profilePath, "Enter your current password to change your email address or password.")
	case errors.Is(err, accounts.ErrRegistered):
		return c.redirectAlert(profilePath, "That email address is already in use.")
	case errors.Is(err, accounts.ErrChallenge), errors.Is(err, accounts.ErrProfile), errors.Is(err, accounts.ErrPassword):
		return c.redirectAlert(profilePath, err.Error())
	}
	return nil, err
}

type Avatars struct{ ApplicationController }

func (c Avatars) actions() web.Actions {
	return web.BindActions(c, web.Methods[*Avatars]{Show: (*Avatars).Show, Destroy: (*Avatars).Destroy})
}

func (c *Avatars) Show(ctx context.Context) (web.Response, error) {
	if token := c.Request.PathValue("token"); token != "me" {
		portrait, err := accounts.PortraitFor(ctx, c.DB, token)
		if err != nil {
			return nil, err
		}
		return c.portrait(portrait)
	}
	avatar, err := accounts.Avatars.Find(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	photo := storage.Preview(avatar.Data)
	if photo == nil {
		return web.Head(404), nil
	}
	return func(w http.ResponseWriter) error {
		photo(w, c.Request)
		return nil
	}, nil
}

func (c *Avatars) Destroy(ctx context.Context) (web.Response, error) {
	_, err := accounts.Avatars.Where(accounts.Avatars.UserID.Eq(c.UserID)).DeleteAll(ctx, c.DB)
	return web.RedirectTo(profilePath, 302), err
}

type schemeOption struct {
	Value, Icon, Label string
	Checked            bool
}

func (c *Profiles) Schemes() []schemeOption {
	return []schemeOption{
		{"light", "sun.svg", "Always light", c.Scheme == "light"},
		{"dark", "moon.svg", "Always dark", c.Scheme == "dark"},
		{"auto", "laptop.svg", "Same as device", c.Scheme == ""},
	}
}
