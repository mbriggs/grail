package web

import (
	"context"
	"mime/multipart"
	"net/http"
	"regexp"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

type Bots struct{ PageController }

var botPage = web.Page("bots/form", web.WithID((*Bots).Edit))

func (c Bots) actions() web.Actions {
	c.Heading, c.Paths = "Chat bots", web.Paths(c.BotsPath())
	index := web.Page("bots/index", (*Bots).Index)
	c.Views = loadViews(index, botPage)
	return web.BindActions(c, web.Methods[*Bots]{
		Index: index.Run, New: (*Bots).New, Edit: botPage.Run,
		Create: (*Bots).Create, Update: web.WithID((*Bots).save),
		Destroy: web.WithID((*Bots).Destroy),
		Custom:  web.Custom[*Bots]{"ResetKey": web.WithID((*Bots).ResetKey)},
	}, web.HTMLOnly)
}

func (*Bots) Filters() web.Filters[*Bots] {
	return web.Filters[*Bots]{{Before: (*Bots).requireAdmin}}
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
	web.FormTarget
	accounts.BotEdit
	AvatarPath, Alert, KeyPath string
}

func (c *Bots) New(context.Context) (web.Response, error) {
	c.Heading = "New chat bot"
	form := botForm{FormTarget: c.Paths.Form(0), AvatarPath: "/assets/default-bot-avatar.svg", Alert: c.Feedback().Alert}
	return botPage.Render(c, form, http.StatusOK), nil
}

func (c *Bots) Edit(ctx context.Context, id int64) (botForm, error) {
	c.Heading = "Edit bot"
	edit, avatar, err := accounts.BotForEdit(ctx, c.DB, c.UserID, id)
	if err != nil {
		return botForm{}, err
	}
	target := c.Paths.Form(id)
	return botForm{FormTarget: target, BotEdit: edit, KeyPath: target.Action + "/key", AvatarPath: avatar, Alert: c.Feedback().Alert}, nil
}

type botInput struct {
	accounts.BotEdit
	Photo *multipart.FileHeader `db:"avatar"`
}

var botFields = controllers.UserFields[botInput]("name", "webhook_url")

func (c *Bots) Create(ctx context.Context) (web.Response, error) {
	return c.save(ctx, 0)
}

func (c *Bots) save(ctx context.Context, id int64) (web.Response, error) {
	input, err := web.Permitted(c.Request, botFields)
	if err != nil {
		return web.Head(400), nil
	}
	edit := input.BotEdit
	path := c.Paths.New()
	if id != 0 {
		path = c.Paths.Edit(id)
		edit.KeepName = !botFields.Supplied(c.Request.PostForm, model.Field[botInput, string]("name"))
	}
	if response, err := c.ReadAvatar(input.Photo, &edit.Avatar, path); response != nil || err != nil {
		return response, err
	}
	if id == 0 {
		err = accounts.CreateBot(ctx, c.DB, c.UserID, edit)
	} else {
		err = accounts.UpdateBot(ctx, c.DB, c.UserID, id, edit)
	}
	if err == accounts.ErrBot {
		return c.RedirectAlert(path, err.Error())
	}
	return c.moderated(c.BotsPath(), err)
}

func (c *Bots) ResetKey(ctx context.Context, id int64) (web.Response, error) {
	return c.moderated(c.BotsPath(), accounts.ResetBotKey(ctx, c.DB, c.UserID, id))
}

func (c *Bots) Destroy(ctx context.Context, id int64) (web.Response, error) {
	return c.moderated(c.BotsPath(), accounts.DeactivateBot(ctx, c.DB, c.UserID, id))
}
