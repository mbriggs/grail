package account

import (
	"context"
	"mime/multipart"
	"net/http"
	"regexp"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

type BotsController struct{ BaseController }

var botPage = web.Page("account/bots/form", web.WithID((*BotsController).Edit))

func (c BotsController) actions() web.Actions {
	c.Heading, c.Paths = "Chat bots", web.Paths(c.BotsPath())
	index := web.Page("account/bots/index", (*BotsController).Index)
	c.LoadViews(index, botPage)
	return web.BindActions(c, web.Methods[*BotsController]{
		Index: index.Run, New: (*BotsController).New, Edit: botPage.Run,
		Create: (*BotsController).Create, Update: web.WithID((*BotsController).save),
		Destroy: web.WithID((*BotsController).Destroy),
		Custom:  web.Custom[*BotsController]{"ResetKey": web.WithID((*BotsController).ResetKey)},
	}, web.HTMLOnly)
}

func (*BotsController) Filters() web.Filters[*BotsController] {
	return web.Filters[*BotsController]{{Before: (*BotsController).requireAdmin}}
}

func (c *BotsController) Index(ctx context.Context) ([]accounts.BotListing, error) {
	return accounts.BotDirectory(ctx, c.DB, c.UserID)
}

// These values are pasted into a shell. Limit the request authority to
// hostname, IP literal and port characters even when HTML escaping is safe.
var commandHost = regexp.MustCompile(`^[a-zA-Z0-9.\[\]:_-]+$`)

type command struct{ Heading, Icon, Label, Text string }

func (c *BotsController) Commands(id int64, key string) []command {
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

func (c *BotsController) New(context.Context) (web.Response, error) {
	c.Heading = "New chat bot"
	form := botForm{FormTarget: c.Paths.Form(0), AvatarPath: "/assets/default-bot-avatar.svg", Alert: c.Feedback().Alert}
	return botPage.Render(c, form, http.StatusOK), nil
}

func (c *BotsController) Edit(ctx context.Context, id int64) (botForm, error) {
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

func (c *BotsController) Create(ctx context.Context) (web.Response, error) {
	return c.save(ctx, 0)
}

func (c *BotsController) save(ctx context.Context, id int64) (web.Response, error) {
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

func (c *BotsController) ResetKey(ctx context.Context, id int64) (web.Response, error) {
	return c.moderated(c.BotsPath(), accounts.ResetBotKey(ctx, c.DB, c.UserID, id))
}

func (c *BotsController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	return c.moderated(c.BotsPath(), accounts.DeactivateBot(ctx, c.DB, c.UserID, id))
}

func (*BotsController) BotNameHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Name the bot",
		Spanish:    "Nombrar al bot",
		French:     "Nommer le bot",
		Hindi:      "बॉट का नाम दें",
		German:     "Benenne den Bot",
		Portuguese: "Dê um nome ao bot",
		Japanese:   "ボットに名前を付ける",
	}
}

func (*BotsController) WebhookHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Webhook URL",
		Spanish:    "URL del Webhook",
		French:     "URL du webhook",
		Hindi:      "वेबहुक URL",
		German:     "Webhook-URL",
		Portuguese: "URL do Webhook",
		Japanese:   "Webhook URL",
	}
}

func (*BotsController) BotsHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Chat bots. With Chat bots, other sites and services can post updates directly to Campfire.",
		Spanish:    "Bots de chat. Con los bots de chat, otros sitios y servicios pueden publicar actualizaciones directamente en Campfire.",
		French:     "Bots de discussion. Avec les bots de discussion, d'autres sites et services peuvent publier des mises à jour directement sur Campfire.",
		Hindi:      "चैट बॉट। चैट बॉट के साथ, अन्य साइटों और सेवाएं सीधे कैम्पफायर में अपडेट पोस्ट कर सकती हैं।",
		German:     "Chat-Bots. Mit Chat-Bots können andere Websites und Dienste Updates direkt in Campfire veröffentlichen.",
		Portuguese: "Chat bots. Com Chat bots, outros sites e serviços podem postar atualizações diretamente no Campfire.",
		Japanese:   "チャットボット。チャットボットを使用すると、他のサイトやサービスがCampfireに直接更新情報を投稿できます。",
	}
}
