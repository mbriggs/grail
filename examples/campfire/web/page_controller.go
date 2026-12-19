package web

import (
	"context"
	"embed"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type ApplicationHelper struct{}

type PageController struct {
	controllers.ApplicationController
	ApplicationHelper
	helpers.MessageHelper
	helpers.RoomHelper

	MailLinks accounts.MailLinks
	FileLimit chat.AttachmentLimit
	PushKey   string
}

//go:embed all:views
var files embed.FS

func loadViews(entries ...web.ViewBinding) *web.ViewSet {
	return web.MustLoadApplicationViews(files, entries...)
}

// A domain permission check can fail even after a controller filter passes.
// Preserve other failures, including a failed rollback alongside a denial.
func permissionResult(response web.Response, err error) (web.Response, error) {
	if report.IsOnly(err, accounts.ErrForbidden) {
		return web.Head(http.StatusForbidden), nil
	}
	if err != nil {
		return nil, err
	}
	return response, nil
}

func (c *PageController) requireAdmin(context.Context) (web.Response, error) {
	if !c.Administrator {
		return web.Head(403), nil
	}
	c.Header().Set("Referrer-Policy", "no-referrer")
	return nil, nil
}
