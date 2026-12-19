package web

import (
	"mime/multipart"
	"net/url"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Registration struct {
	Access
	VerifiedEmail string
	token         string
}

type registrationInput struct {
	accounts.Registration
	Photo *multipart.FileHeader `db:"avatar"`
}

var registrationFields = signupFields("email_address")
var verifiedFields = signupFields()

func signupFields(extra ...string) params.Selection[registrationInput] {
	names := append([]string{"name", "password"}, extra...)
	return userFields[registrationInput](names...)
}

func userFields[T any](names ...string) params.Selection[T] {
	fields := []model.Attribute[T]{model.Field[T, *multipart.FileHeader]("avatar")}
	for _, name := range names {
		fields = append(fields, model.Field[T, string](name))
	}
	return params.Permit(fields...).WithRoot("user").Must()
}

func (c *Registration) FormPath() string {
	path := c.Request.URL.EscapedPath()
	if c.token != "" {
		path += "?verification_token=" + url.QueryEscape(c.token)
	}
	return path
}

func (c *Registration) register(create func(accounts.Registration) (string, error)) (web.Response, error) {
	fields := registrationFields
	if c.VerifiedEmail != "" {
		fields = verifiedFields
	}
	initial := registrationInput{Registration: accounts.Registration{Email: c.VerifiedEmail}}
	input, err := web.Edit(c.Request, fields)(initial)
	if err != nil {
		return c.redirectAlert(c.FormPath(), accounts.ErrRegistration.Error())
	}

	if response, err := c.avatar(input.Photo, &input.Avatar, c.FormPath()); response != nil || err != nil {
		return response, err
	}
	token, err := create(input.Registration)
	if report.IsOnly(err, accounts.ErrRegistered) {
		return web.RedirectTo(paths.SignInFor(input.Email), 302), nil
	}
	if report.IsOnly(err, accounts.ErrRegistration) {
		return c.redirectAlert(c.FormPath(), err.Error())
	}
	if err != nil {
		return nil, err
	}
	if token == "" {
		return web.RedirectTo("/", 302), nil
	}
	return c.transition(token, "/")
}

func (c *ApplicationController) avatar(file *multipart.FileHeader, dst *[]byte, target string) (web.Response, error) {
	const invalid = "Avatar is too large or can't be read"
	if file == nil {
		return nil, nil
	}
	if file.Size > accounts.AvatarLimit {
		return c.redirectAlert(target, invalid)
	}
	data, err := web.ReadUpload(file)
	if err != nil {
		return nil, err
	}
	*dst, err = accounts.PrepareAvatar(c.Request.Context(), data)
	if err != nil {
		return nil, err
	}
	if *dst == nil {
		return c.redirectAlert(target, invalid)
	}
	return nil, nil
}
