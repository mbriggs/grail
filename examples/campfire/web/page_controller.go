package web

import (
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

type ApplicationHelper struct{}

type PageController struct {
	controllers.ApplicationController
	ApplicationHelper
	helpers.MessageHelper
	helpers.RoomHelper
	helpers.AccountHelper

	MailLinks accounts.MailLinks
	FileLimit chat.AttachmentLimit
	PushKey   string
}

func loadViews(entries ...web.ViewBinding) *web.ViewSet {
	return web.MustLoadApplicationViews(files, entries...)
}
