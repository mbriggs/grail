package web

import (
	"context"
	"errors"
	"mime/multipart"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type ProfilesController struct {
	ApplicationController
	Development bool
}

type profilePage struct {
	accounts.Profile
	chat.ProfileRooms
	feedback
	Transfer sharedLink
}

func (c ProfilesController) actions() web.Actions {
	c.Paths = "/"
	show := web.Page("users/profiles/show", (*ProfilesController).Show)
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*ProfilesController]{Show: show.Run, Update: (*ProfilesController).Update}, web.HTMLOnly)
}

func (c *ProfilesController) Show(ctx context.Context) (profilePage, error) {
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
		control.Delete = paths.AvatarPath("me")
		control.Remove = "Remove avatar"
	}
	return control
}

type profileInput struct {
	accounts.ProfileEdit
	Photo *multipart.FileHeader `db:"avatar"`
}

var profileFields = userFields[profileInput]("name", "email_address", "bio", "password", "password_challenge")

func (c *ProfilesController) Update(ctx context.Context) (web.Response, error) {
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

func (c *ProfilesController) rejected(edit accounts.ProfileEdit, err error) (web.Response, error) {
	if !report.Single(err) {
		return nil, err
	}
	switch {
	case errors.Is(err, accounts.ErrUnauthorized):
		return web.RedirectTo(c.SignInPath(), 302), nil
	case errors.Is(err, accounts.ErrChallenge) && edit.Challenge == "":
		return c.redirectAlert(profilePath, "Enter your current password to change your email address or password.")
	case errors.Is(err, accounts.ErrRegistered):
		return c.redirectAlert(profilePath, "That email address is already in use.")
	case errors.Is(err, accounts.ErrChallenge), errors.Is(err, accounts.ErrProfile), errors.Is(err, accounts.ErrPassword):
		return c.redirectAlert(profilePath, err.Error())
	}
	return nil, err
}

type schemeOption struct {
	Value, Icon, Label string
	Checked            bool
}

func (c *ProfilesController) Schemes() []schemeOption {
	return []schemeOption{
		{"light", "sun.svg", "Always light", c.Scheme == "light"},
		{"dark", "moon.svg", "Always dark", c.Scheme == "dark"},
		{"auto", "laptop.svg", "Same as device", c.Scheme == ""},
	}
}

func (*ProfilesController) CurrentPasswordHelp() translations {
	return translations{
		English:    "Enter your current password",
		Spanish:    "Introduce tu contraseña actual",
		French:     "Saisissez votre mot de passe actuel",
		Hindi:      "अपना वर्तमान पासवर्ड दर्ज करें",
		German:     "Geben Sie Ihr aktuelles Passwort ein",
		Portuguese: "Insira sua senha atual",
		Japanese:   "現在のパスワードを入力してください",
	}
}

func (*ProfilesController) BioHelp() translations {
	return translations{
		English:    "Enter a few words about yourself.",
		Spanish:    "Ingresa algunas palabras sobre ti mismo.",
		French:     "Saisissez quelques mots à propos de vous-même.",
		Hindi:      "अपने बारे में कुछ शब्द लिखें.",
		German:     "Geben Sie ein paar Worte über sich selbst ein.",
		Portuguese: "Insira alguma palavras sobre você.",
		Japanese:   "ご自分について簡単に記入してください。",
	}
}
