package web

import (
	"context"
	"errors"
	"io"
	"net/url"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type Registration struct {
	ApplicationController
	input         domain.Registration
	VerifiedEmail string
	token         string
}

type userField = model.Field[domain.Registration, string]

var userFields = params.Permit(userField("name"), userField("email_address"), userField("password")).WithRoot("user").Must()

func (c *Registration) FormPath() string {
	path := c.Request.URL.EscapedPath()
	if c.token != "" {
		path += "?verification_token=" + url.QueryEscape(c.token)
	}
	return path
}

func (c *Registration) userParams(context.Context) (web.Response, error) {
	r := c.Request
	var err error
	if r.MultipartForm != nil {
		c.input, err = userFields.ApplyMultipart(domain.Registration{}, r.MultipartForm)
	} else {
		c.input, err = userFields.Apply(domain.Registration{}, r.PostForm)
	}
	if err != nil {
		return c.redirectAlert(c.FormPath(), domain.ErrRegistration.Error())
	}

	if c.VerifiedEmail != "" {
		c.input.Email = c.VerifiedEmail
	}
	const invalid = "Avatar is too large or can't be read"
	file, ok := web.SingleFile(r, "user[avatar]", 1<<20)
	if !ok {
		return c.redirectAlert(c.FormPath(), invalid)
	}
	if file == nil {
		return nil, nil
	}
	f, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	c.input.Avatar = storage.Thumbnail(data, 512, 512)
	if c.input.Avatar == nil {
		return c.redirectAlert(c.FormPath(), invalid)
	}
	return nil, nil
}

func (c *Registration) registered(token string, err error) (web.Response, error) {
	if report.Single(err) && errors.Is(err, domain.ErrRegistration) {
		return c.redirectAlert(c.FormPath(), err.Error())
	}
	if err != nil {
		return nil, err
	}
	if token == "" {
		return c.found("/"), nil
	}
	return c.transition(token, "/"), nil
}
