package authentication

import (
	"errors"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

type RegistrationController struct {
	AccessController
	VerifiedEmail string
	code, token   string
}

type registrationInput struct {
	accounts.Registration
	controllers.AvatarUpload
}

type registrationText = model.Field[registrationInput, string]

var registrationFields = controllers.UserFieldsWithAvatar(
	registrationText("name"), registrationText("email_address"), registrationText("password"),
)
var verifiedFields = controllers.UserFieldsWithAvatar(registrationText("name"), registrationText("password"))

func (c *RegistrationController) FormPath() string {
	if c.token != "" {
		return paths.VerifiedJoin(c.code, c.token)
	}
	return c.Request.URL.EscapedPath()
}

func (c *RegistrationController) register(create func(accounts.Registration) (string, error)) (web.Response, error) {
	fields := registrationFields
	if c.VerifiedEmail != "" {
		fields = verifiedFields
	}
	initial := registrationInput{Registration: accounts.Registration{Email: c.VerifiedEmail}}
	input, err := web.Edit(c.Request, fields)(initial)
	if err != nil {
		return c.RedirectAlert(c.FormPath(), accounts.ErrRegistration.Error())
	}

	if response, err := c.ReadAvatar(input.Photo, &input.Avatar, c.FormPath()); response != nil || err != nil {
		return response, err
	}
	token, err := create(input.Registration)
	if errors.Is(err, accounts.ErrRegistered) {
		return web.RedirectTo(paths.SignInFor(input.Email), 302), nil
	}
	if errors.Is(err, accounts.ErrRegistration) {
		return c.RedirectAlert(c.FormPath(), err.Error())
	}
	if err != nil {
		return nil, err
	}
	if token == "" {
		return web.RedirectTo("/", 302), nil
	}
	return c.Transition(token, "/")
}
