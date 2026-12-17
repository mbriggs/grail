package web

import (
	"context"
	"fmt"
	"regexp"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

const botsPath = "/account/bots"

type Bots struct {
	ApplicationController
	target int64
}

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
		{Before: (*Bots).authorize},
		{Before: (*Bots).setBot, Only: []string{"Edit", "Update", "Destroy", "ResetKey"}},
	}
}

func (c *Bots) authorize(ctx context.Context) (web.Response, error) {
	u, err := domain.Users.Find(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	if u.Role != "administrator" || u.Status != "active" {
		return status(403), nil
	}
	c.Header().Set("Referrer-Policy", "no-referrer")
	return nil, nil
}

func (c *Bots) setBot(context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	c.target = id
	return nil, err
}

func (c *Bots) Index(ctx context.Context) ([]domain.BotListing, error) {
	return domain.BotDirectory(ctx, c.DB, c.UserID)
}

// These values are pasted into a shell. Limit the request authority to
// hostname, IP literal and port characters even when HTML escaping is safe.
var commandHost = regexp.MustCompile(`^[a-zA-Z0-9.\[\]:_-]+$`)

type command struct{ Heading, Icon, Label, Text string }

func (c *Bots) Commands(id int64, key string) []command {
	if !commandHost.MatchString(c.Request.Host) {
		return nil
	}
	scheme := "http"
	if web.IsHTTPS(c.Request) {
		scheme = "https"
	}
	base := fmt.Sprintf("%s://%s/rooms/%d/", scheme, c.Request.Host, id)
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
	domain.BotEdit
	AvatarPath, Alert, Action, Method, KeyPath string
}

func (c *Bots) New(ctx context.Context) (botForm, error) {
	c.Heading = "New chat bot"
	alert, err := c.alert(ctx)
	return botForm{Action: botsPath, Method: "POST", AvatarPath: "/assets/default-bot-avatar.svg", Alert: alert}, err
}

func (c *Bots) Edit(ctx context.Context) (botForm, error) {
	c.Heading = "Edit bot"
	edit, avatar, err := domain.BotForEdit(ctx, c.DB, c.UserID, c.target)
	if err != nil {
		return botForm{}, err
	}
	alert, err := c.alert(ctx)
	return botForm{BotEdit: edit, Action: c.Paths.Show(c.target), KeyPath: c.Paths.Show(c.target) + "/key", Method: "PATCH", AvatarPath: avatar, Alert: alert}, err
}

type botField = model.Field[domain.BotEdit, string]

var botFields = params.Permit(botField("name"), botField("webhook_url")).WithRoot("user").Must()

func (c *Bots) Save(ctx context.Context) (web.Response, error) {
	edit, err := web.Permitted(c.Request, botFields)
	if err != nil {
		return status(400), nil
	}
	path := c.Paths.New()
	if c.target != 0 {
		path = c.Paths.Edit(c.target)
	}
	if response, err := c.avatar(&edit.Avatar, path); response != nil || err != nil {
		return response, err
	}
	if c.target == 0 {
		err = domain.CreateBot(ctx, c.DB, c.UserID, edit)
	} else {
		err = domain.UpdateBot(ctx, c.DB, c.UserID, c.target, edit)
	}
	if err == domain.ErrBot {
		return c.redirectAlert(path, err.Error())
	}
	return c.moderated(botsPath, err)
}

func (c *Bots) ResetKey(ctx context.Context) (web.Response, error) {
	return c.moderated(botsPath, domain.ResetBotKey(ctx, c.DB, c.UserID, c.target))
}

func (c *Bots) Destroy(ctx context.Context) (web.Response, error) {
	return c.moderated(botsPath, domain.DeactivateBot(ctx, c.DB, c.UserID, c.target))
}
