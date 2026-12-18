package web

import (
	"context"
	"mime/multipart"
	"regexp"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

const botsPath = "/account/bots"

type Bots struct{ ApplicationController }

func (c Bots) actions() web.Actions {
	c.Heading, c.Paths = "Chat bots", botsPath
	index := web.Page("bots/index", (*Bots).Index)
	form := web.Page("bots/form", (*Bots).New)
	edit := web.Page("bots/form", (*Bots).Edit)
	c.Views = loadViews(index, form)
	return web.BindActions(c, web.Methods[*Bots]{
		Index: index.Run, New: form.Run, Edit: edit.Run,
		Create: (*Bots).Save, Update: (*Bots).Save, Destroy: (*Bots).Destroy,
		Custom: web.Custom[*Bots]{"ResetKey": (*Bots).ResetKey},
	}, web.HTMLOnly)
}

func (*Bots) Filters() web.Filters[*Bots] {
	return web.Filters[*Bots]{
		{Before: (*Bots).requireAdmin},
		{Before: (*Bots).RequireID, Only: []string{"Edit", "Update", "Destroy", "ResetKey"}},
	}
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
	base := c.AbsoluteURL(web.Paths("/rooms").Show(id) + "/")
	path := base + key + "/messages"
	api := base + "bot/messages"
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

func (c *Bots) New(ctx context.Context) (botForm, error) {
	c.Heading = "New chat bot"
	alert, err := c.alert(ctx)
	return botForm{Action: botsPath, Method: "POST", AvatarPath: "/assets/default-bot-avatar.svg", Alert: alert}, err
}

func (c *Bots) Edit(ctx context.Context) (botForm, error) {
	c.Heading = "Edit bot"
	edit, avatar, err := accounts.BotForEdit(ctx, c.DB, c.UserID, c.ResourceID)
	if err != nil {
		return botForm{}, err
	}
	alert, err := c.alert(ctx)
	return botForm{BotEdit: edit, Action: c.Paths.Show(c.ResourceID), KeyPath: c.Paths.Show(c.ResourceID) + "/key", Method: "PATCH", AvatarPath: avatar, Alert: alert}, err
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
	if c.ResourceID != 0 {
		path = c.Paths.Edit(c.ResourceID)
		edit.KeepName = !botFields.Supplied(c.Request.PostForm, model.Field[botInput, string]("name"))
	}
	if response, err := c.avatar(input.Photo, &edit.Avatar, path); response != nil || err != nil {
		return response, err
	}
	if c.ResourceID == 0 {
		err = accounts.CreateBot(ctx, c.DB, c.UserID, edit)
	} else {
		err = accounts.UpdateBot(ctx, c.DB, c.UserID, c.ResourceID, edit)
	}
	if err == accounts.ErrBot {
		return c.redirectAlert(path, err.Error())
	}
	return c.moderated(botsPath, err)
}

func (c *Bots) ResetKey(ctx context.Context) (web.Response, error) {
	return c.moderated(botsPath, accounts.ResetBotKey(ctx, c.DB, c.UserID, c.ResourceID))
}

func (c *Bots) Destroy(ctx context.Context) (web.Response, error) {
	return c.moderated(botsPath, accounts.DeactivateBot(ctx, c.DB, c.UserID, c.ResourceID))
}
