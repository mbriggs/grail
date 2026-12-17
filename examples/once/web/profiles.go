package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

const profilePath = "/users/me/profile"

type Profiles struct{ ApplicationController }
type profilePage struct {
	domain.Profile
	feedback
	Transfer string
}

func (c Profiles) actions() web.Actions {
	c.Paths = "/"
	show := web.Page("profiles/show", (*Profiles).Show).WithLayout("layouts/panel")
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*Profiles]{Show: show.Run, Update: (*Profiles).Update}, web.HTMLOnly)
}

func (c *Profiles) Show(ctx context.Context) (profilePage, error) {
	profile, err := domain.ProfileFor(ctx, c.DB, c.UserID)
	if err != nil {
		return profilePage{}, err
	}
	c.Heading = profile.Name
	link, err := c.transfer(ctx, c.UserID)
	if err != nil {
		return profilePage{}, err
	}
	messages, err := c.feedback()
	return profilePage{Profile: profile, feedback: messages, Transfer: link}, err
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

type profileField = model.Field[domain.ProfileEdit, string]

var profileFields = params.Permit(profileField("name"), profileField("email_address"), profileField("bio"), profileField("password"), profileField("password_challenge")).WithRoot("user").Must()

func (c *Profiles) Update(ctx context.Context) (web.Response, error) {
	edit, fieldsErr := web.Permitted(c.Request, profileFields)
	// Avatar-only forms have no scalar fields. Reject malformed scalar
	// values even when the request also carries a valid image.
	if fieldsErr != nil {
		issues, ok := errors.AsType[model.Errors[domain.ProfileEdit]](fieldsErr)
		if !ok || !issues.HasCode(nil, "missing") {
			return web.Head(400), nil
		}
	}
	if edit.Challenge != "" {
		limit := web.RateLimit{Scope: "profile", Max: 10, Within: 3 * time.Minute}
		ok, err := limit.Allow(ctx, c.Limits, web.RemoteIP(c.Request))
		if err != nil {
			return nil, err
		}
		if !ok {
			return c.redirectAlert(profilePath, "Too many attempts. Try again in a few minutes.")
		}
	}
	if response, err := c.avatar(&edit.Avatar, profilePath); response != nil || err != nil {
		return response, err
	}
	if fieldsErr != nil && edit.Avatar == nil {
		return web.Head(400), nil
	}
	token, err := domain.UpdateProfile(ctx, c.DB, c.UserID, sessionCookie.Token(c.Request), edit)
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

func (c *Profiles) rejected(edit domain.ProfileEdit, err error) (web.Response, error) {
	if !report.Single(err) {
		return nil, err
	}
	switch {
	case errors.Is(err, domain.ErrUnauthorized):
		return c.found("/session/new"), nil
	case errors.Is(err, domain.ErrChallenge) && edit.Challenge == "":
		return c.redirectAlert(profilePath, "Enter your current password to change your email address or password.")
	case errors.Is(err, domain.ErrChallenge), errors.Is(err, domain.ErrProfile), errors.Is(err, domain.ErrPassword), errors.Is(err, domain.ErrRegistered):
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
		portrait, err := domain.PortraitFor(ctx, c.DB, token)
		if err != nil {
			return nil, err
		}
		return c.portrait(portrait)
	}
	avatar, err := domain.Avatars.Find(ctx, c.DB, c.UserID)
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
	_, err := domain.Avatars.Where(domain.Avatars.UserID.Eq(c.UserID)).DeleteAll(ctx, c.DB)
	return c.found(profilePath), err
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
