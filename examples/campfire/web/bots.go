package web

import (
	"context"
	"mime/multipart"
	"regexp"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

type Bots struct {
	ApplicationController
	botID int64
}

func (c Bots) actions() web.Actions {
	c.Heading, c.Paths = "Chat bots", web.Paths(c.BotsPath())
	index := web.Page("bots/index", (*Bots).Index)
	form := web.Page("bots/form", (*Bots).Form)
	c.Views = loadViews(index, form)
	return web.BindActions(c, web.Methods[*Bots]{
		Index: index.Run, New: form.Run, Edit: form.Run,
		Create: (*Bots).Save, Update: (*Bots).Save, Destroy: (*Bots).Destroy,
		Custom: web.Custom[*Bots]{"ResetKey": (*Bots).ResetKey},
	}, web.HTMLOnly)
}

func (*Bots) Filters() web.Filters[*Bots] {
	return web.Filters[*Bots]{
		{Before: (*Bots).requireAdmin},
		{Before: (*Bots).setBotID, Only: []string{"Edit", "Update", "Destroy", "ResetKey"}},
	}
}

func (c *Bots) setBotID(context.Context) (web.Response, error) {
	var err error
	c.botID, err = web.ID(c.Request)
	return nil, err
}

func (c *Bots) Index(ctx context.Context) ([]accounts.BotListing, error) {
	return accounts.BotDirectory(ctx, c.DB, c.UserID)
}

// These values are pasted into a shell. Limit the request authority to
// hostname, IP literal and port characters even when HTML escaping is safe.
var commandHost = regexp.MustCompile(`^[a-zA-Z0-9.\[\]:_-]+$`)

type command struct{ Heading, Icon, Label, Text string }

func (c *Bots) Commands(id int64, key string) []command {
	if !commandHost.MatchString(c.Request.Host) {
		return nil
	}
	path := c.AbsoluteURL(paths.BotMessages(id, key))
	api := c.AbsoluteURL(paths.BotMessages(id, "bot"))
	bearer := "curl -H 'Authorization: Bearer " + key + "' "
	const message = "-d 'Hello!' "
	const file = `-F "attachment=@/path/to/file" `
	return []command{
		{"Key in the URL", "messages-outlined", "curl command for posting messages, key in the URL", "curl " + message + path},
		{"", "attachment", "curl command for posting attachments, key in the URL", "curl " + file + path},
		{"Key in a header", "messages-outlined", "curl command for posting messages, key in a header", bearer + message + api},
		{"", "attachment", "curl command for posting attachments, key in a header", bearer + file + api},
	}
}

type botForm struct {
	accounts.BotEdit
	AvatarPath, Alert, Action, Method, KeyPath string
}

func (c *Bots) Form(ctx context.Context) (botForm, error) {
	if c.botID == 0 {
		c.Heading = "New chat bot"
		return botForm{Action: c.BotsPath(), Method: "POST", AvatarPath: "/assets/default-bot-avatar.svg", Alert: c.feedback().Alert}, nil
	}
	c.Heading = "Edit bot"
	edit, avatar, err := accounts.BotForEdit(ctx, c.DB, c.UserID, c.botID)
	if err != nil {
		return botForm{}, err
	}
	return botForm{BotEdit: edit, Action: c.Paths.Show(c.botID), KeyPath: c.Paths.Show(c.botID) + "/key", Method: "PATCH", AvatarPath: avatar, Alert: c.feedback().Alert}, nil
}

type botInput struct {
	accounts.BotEdit
	Photo *multipart.FileHeader `db:"avatar"`
}

var botFields = userFields[botInput]("name", "webhook_url")

func (c *Bots) Save(ctx context.Context) (web.Response, error) {
	input, err := web.Permitted(c.Request, botFields)
	if err != nil {
		return web.Head(400), nil
	}
	edit := input.BotEdit
	path := c.Paths.New()
	if c.botID != 0 {
		path = c.Paths.Edit(c.botID)
		edit.KeepName = !botFields.Supplied(c.Request.PostForm, model.Field[botInput, string]("name"))
	}
	if response, err := c.avatar(input.Photo, &edit.Avatar, path); response != nil || err != nil {
		return response, err
	}
	if c.botID == 0 {
		err = accounts.CreateBot(ctx, c.DB, c.UserID, edit)
	} else {
		err = accounts.UpdateBot(ctx, c.DB, c.UserID, c.botID, edit)
	}
	if err == accounts.ErrBot {
		return c.redirectAlert(path, err.Error())
	}
	return c.moderated(c.BotsPath(), err)
}

func (c *Bots) ResetKey(ctx context.Context) (web.Response, error) {
	return c.moderated(c.BotsPath(), accounts.ResetBotKey(ctx, c.DB, c.UserID, c.botID))
}

func (c *Bots) Destroy(ctx context.Context) (web.Response, error) {
	return c.moderated(c.BotsPath(), accounts.DeactivateBot(ctx, c.DB, c.UserID, c.botID))
}
