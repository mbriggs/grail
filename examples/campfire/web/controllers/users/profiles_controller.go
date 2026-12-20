package users

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type ProfilesController struct {
	controllers.ApplicationController
	Development bool
}

type profilePage struct {
	accounts.Profile
	chat.ProfileRooms
	controllers.Feedback
	Transfer helpers.SharedLink
}

const (
	ProfileView web.View[*ProfilesController, profilePage] = "users/profiles/show.html.grail"
	avatarFrame web.View[*ProfilesController, profilePage] = "users/profiles/_avatar.html.grail"
)

func (c ProfilesController) actions() web.Actions {
	c.Paths = "/"
	c.LoadViews(web.WithLayout(ProfileView, "layouts/application"), avatarFrame)
	return web.BindActions(c, web.Methods[*ProfilesController]{Show: (*ProfilesController).Show, Update: (*ProfilesController).Update}, web.HTMLOnly)
}

func (c *ProfilesController) Show(ctx context.Context) (web.Response, error) {
	profile, err := c.Viewer.Profile(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	data := profilePage{Profile: profile, Feedback: c.Feedback()}
	if c.WantsFrame("profile-avatar") {
		return web.RenderView(c, avatarFrame, data, 200), nil
	}
	c.Heading = profile.Name
	data.ProfileRooms, err = chat.RoomsForProfile(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	data.Transfer, err = c.TransferLink(ctx, c.UserID)
	return web.RenderView(c, ProfileView, data, 200), err
}

func (p profilePage) AvatarControl() helpers.PhotoControl {
	control := helpers.PhotoControl{Action: paths.ProfilePath, Field: "user[avatar]", Label: "Avatar", Source: p.AvatarPath, Alt: "Initials"}
	if p.Avatar {
		control.Alt = "Your avatar"
		control.Delete = paths.AvatarPath("me")
		control.Remove = "Remove avatar"
	}
	return control
}

type profileInput struct {
	controllers.AvatarUpload
	accounts.ProfileEdit
}

type profileText = model.Field[profileInput, string]

var profileFields = controllers.UserFieldsWithAvatar(
	profileText("name"), profileText("email_address"), profileText("bio"),
	profileText("password"), profileText("password_challenge"),
)

func (c *ProfilesController) Update(ctx context.Context) (web.Response, error) {
	input, err := web.Permitted(c.Request, profileFields)
	if err != nil {
		return controllers.InvalidInput(err)
	}
	edit := input.ProfileEdit
	if edit.Challenge != "" {
		ok, allowAttemptErr := c.AllowAttempt(ctx, "profile")
		if allowAttemptErr != nil {
			return nil, allowAttemptErr
		}
		if !ok {
			return c.RedirectAlert(paths.ProfilePath, "Too many attempts. Try again in a few minutes.")
		}
	}
	if response, readAvatarErr := c.ReadAvatar(ctx, input.Photo, &edit.Avatar, paths.ProfilePath); response != nil || readAvatarErr != nil {
		return response, readAvatarErr
	}
	token, err := accounts.UpdateProfile(ctx, c.DB, c.UserID, controllers.SessionCookie.Token(c.Request), edit)
	if err != nil {
		return c.rejected(edit, err)
	}
	notice := "✓"
	if edit.Avatar != nil {
		notice = "It may take up to 30 minutes to change everywhere."
	}
	if token != "" {
		if err := controllers.SessionCookie.Set(c, c.Request, token); err != nil {
			return nil, err
		}
	}
	return c.RedirectNotice(paths.ProfilePath, notice)
}

func (c *ProfilesController) rejected(edit accounts.ProfileEdit, err error) (web.Response, error) {
	switch {
	case report.IsOnly(err, accounts.ErrUnauthorized):
		return web.RedirectTo(c.SignInPath(), 302), nil
	case report.IsOnly(err, accounts.ErrChallenge) && edit.Challenge == "":
		return c.RedirectAlert(paths.ProfilePath, "Enter your current password to change your email address or password.")
	case report.IsOnly(err, accounts.ErrRegistered):
		return c.RedirectAlert(paths.ProfilePath, "That email address is already in use.")
	}
	if message, ok := controllers.ValidationMessage(err, accounts.ErrChallenge, accounts.ErrProfile, accounts.ErrPassword); ok {
		return c.RedirectAlert(paths.ProfilePath, message)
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

func (*ProfilesController) CurrentPasswordHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Enter your current password",
		Spanish:    "Introduce tu contraseña actual",
		French:     "Saisissez votre mot de passe actuel",
		Hindi:      "अपना वर्तमान पासवर्ड दर्ज करें",
		German:     "Geben Sie Ihr aktuelles Passwort ein",
		Portuguese: "Insira sua senha atual",
		Japanese:   "現在のパスワードを入力してください",
	}
}

func (*ProfilesController) BioHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Enter a few words about yourself.",
		Spanish:    "Ingresa algunas palabras sobre ti mismo.",
		French:     "Saisissez quelques mots à propos de vous-même.",
		Hindi:      "अपने बारे में कुछ शब्द लिखें.",
		German:     "Geben Sie ein paar Worte über sich selbst ein.",
		Portuguese: "Insira alguma palavras sobre você.",
		Japanese:   "ご自分について簡単に記入してください。",
	}
}
