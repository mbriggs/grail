package users

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/model"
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
	c.LoadViews(ProfileView, avatarFrame.WithoutLayout())
	return web.BindActions(c, web.Methods[*ProfilesController]{Show: (*ProfilesController).Show, Update: (*ProfilesController).Update}, web.HTMLOnly)
}

func (c *ProfilesController) Show(ctx context.Context) (web.Response, error) {
	profile, err := c.Viewer.Profile(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	data := profilePage{Profile: profile, Feedback: c.Feedback()}
	if c.WantsFrame("profile-avatar") {
		return web.Render(c, avatarFrame, data, 200), nil
	}
	return c.page(ctx, data, 200)
}

func (c *ProfilesController) page(ctx context.Context, data profilePage, status int) (web.Response, error) {
	c.Heading = data.Name
	var err error
	data.ProfileRooms, err = chat.RoomsForProfile(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	data.Transfer, err = c.TransferLink(ctx, c.UserID)
	return web.Render(c, ProfileView, data, status), err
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
).WithBlankStrings()

func (c *ProfilesController) Update(ctx context.Context) (web.Response, error) {
	input, err := web.Permitted(c.Request, profileFields)
	if err != nil {
		return web.InvalidInput(err)
	}
	edit := input.ProfileEdit
	if edit.Challenge != "" {
		ok, allowAttemptErr := c.AllowAttempt(ctx, "profile")
		if allowAttemptErr != nil {
			return nil, allowAttemptErr
		}
		if !ok {
			return c.redisplay(ctx, edit, "Too many attempts. Try again in a few minutes.", http.StatusTooManyRequests)
		}
	}
	if response, readAvatarErr := c.ReadAvatar(ctx, input.Photo, &edit.Avatar, paths.ProfilePath); response != nil || readAvatarErr != nil {
		return response, readAvatarErr
	}
	token, err := accounts.UpdateProfile(ctx, c.Store, c.UserID, controllers.SessionCookie.Token(c.Request), edit)
	if err != nil {
		return c.rejected(ctx, edit, err)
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

func (c *ProfilesController) rejected(ctx context.Context, edit accounts.ProfileEdit, err error) (web.Response, error) {
	switch controllers.AccountStatus(err) {
	case http.StatusUnauthorized:
		return c.Redirect(c.SignInPath(), 302), nil
	case http.StatusConflict:
		return c.redisplay(ctx, edit, "That email address is already in use.", http.StatusConflict)
	}
	if message, ok := web.ValidationMessage(err, accounts.ErrChallenge, accounts.ErrProfile, accounts.ErrPassword); ok {
		if edit.Challenge == "" && errors.Is(err, accounts.ErrChallenge) {
			message = "Enter your current password to change your email address or password."
		}
		return c.redisplay(ctx, edit, message, http.StatusUnprocessableEntity)
	}
	return nil, err
}

// redisplay shows a rejected form as it was sent, apart from the passwords.
func (c *ProfilesController) redisplay(ctx context.Context, edit accounts.ProfileEdit, message string, status int) (web.Response, error) {
	saved, err := c.Viewer.Profile(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	data := profilePage{Profile: saved, Feedback: controllers.Feedback{Alert: message}}
	// Another device may have changed the address, which the form would then change back.
	if edit.Email != nil && *edit.Email != saved.Email {
		data.Alert += " Your saved email address is " + saved.Email + "."
	}
	for field, sent := range map[*string]*string{&data.Name: edit.Name, &data.Email: edit.Email, &data.Bio: edit.Bio} {
		if sent != nil {
			*field = *sent
		}
	}
	return c.page(ctx, data, status)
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
