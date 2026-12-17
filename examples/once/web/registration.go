package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage/webp"
	"github.com/mbriggs/grail/web"
)

type Registration struct {
	Access
	input         domain.Registration
	VerifiedEmail string
	token         string
}

type userField = model.Field[domain.Registration, string]

var userFields = params.Permit(userField("name"), userField("email_address"), userField("password")).WithRoot("user").Must()

var verifiedFields = params.Permit(userField("name"), userField("password")).WithRoot("user").Must()

func (c *Registration) FormPath() string {
	path := c.Request.URL.EscapedPath()
	if c.token != "" {
		path += "?verification_token=" + url.QueryEscape(c.token)
	}
	return path
}

func (c *Registration) userParams(context.Context) (web.Response, error) {
	fields := userFields
	if c.VerifiedEmail != "" {
		fields = verifiedFields
	}
	var err error
	c.input, err = web.FormEdit(c.Request, fields)(domain.Registration{Email: c.VerifiedEmail})
	if err != nil {
		return c.redirectAlert(c.FormPath(), domain.ErrRegistration.Error())
	}

	return c.avatar(&c.input.Avatar, c.FormPath())
}

// A file alone is a valid patch. A file alongside malformed fields must
// never turn a rejected submission into a partial update.
func userEdit[T any](r *http.Request, fields params.Selection[T]) (T, error) {
	edit, err := web.Permitted(r, fields)
	if err != nil && r.MultipartForm != nil && len(r.MultipartForm.File["user[avatar]"]) != 0 {
		if issues, ok := errors.AsType[model.Errors[T]](err); ok && issues.Len() == 1 && issues.HasCode(nil, "missing") {
			return edit, nil
		}
	}
	return edit, err
}

func (c *ApplicationController) avatar(dst *[]byte, target string) (web.Response, error) {
	r := c.Request
	const invalid = "Avatar is too large or can't be read"
	file, ok := web.SingleFile(r, "user[avatar]", 1<<20)
	if !ok {
		return c.redirectAlert(target, invalid)
	}
	if file == nil {
		return nil, nil
	}
	data, err := web.ReadUpload(file)
	if err != nil {
		return nil, err
	}
	*dst, err = webp.Thumbnail(r.Context(), data, 512, 512)
	if err != nil {
		return nil, err
	}
	if *dst == nil {
		return c.redirectAlert(target, invalid)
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
	return c.transition(token, "/")
}
