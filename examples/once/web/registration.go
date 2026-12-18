package web

import (
	"context"
	"errors"
	"mime/multipart"
	"net/url"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage/webp"
	"github.com/mbriggs/grail/web"
)

type Registration struct {
	Access
	input         accounts.Registration
	VerifiedEmail string
	token         string
}

type registrationInput struct {
	accounts.Registration
	Photo *multipart.FileHeader `db:"avatar"`
}

var registrationFields = userFields[registrationInput]("name", "email_address", "password")

var verifiedFields = userFields[registrationInput]("name", "password")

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

func (c *Registration) userParams(context.Context) (web.Response, error) {
	fields := registrationFields
	if c.VerifiedEmail != "" {
		fields = verifiedFields
	}
	initial := registrationInput{Registration: accounts.Registration{Email: c.VerifiedEmail}}
	input, err := web.FormEdit(c.Request, fields)(initial)
	if err != nil {
		return c.redirectAlert(c.FormPath(), accounts.ErrRegistration.Error())
	}

	c.input = input.Registration
	return c.avatar(input.Photo, &c.input.Avatar, c.FormPath())
}

func (c *ApplicationController) avatar(file *multipart.FileHeader, dst *[]byte, target string) (web.Response, error) {
	const invalid = "Avatar is too large or can't be read"
	if file == nil {
		return nil, nil
	}
	if file.Size > 1<<20 {
		return c.redirectAlert(target, invalid)
	}
	data, err := web.ReadUpload(file)
	if err != nil {
		return nil, err
	}
	*dst, err = webp.Thumbnail(c.Request.Context(), data, 512, 512)
	if err != nil {
		return nil, err
	}
	if *dst == nil {
		return c.redirectAlert(target, invalid)
	}
	return nil, nil
}

func (c *Registration) registered(token string, err error) (web.Response, error) {
	if report.Single(err) && errors.Is(err, accounts.ErrRegistration) {
		return c.redirectAlert(c.FormPath(), err.Error())
	}
	if err != nil {
		return nil, err
	}
	if token == "" {
		return c.found("/"), nil
	}
	return c.transition(token, "/")
}
