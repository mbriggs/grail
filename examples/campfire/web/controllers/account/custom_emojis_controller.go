package account

import (
	"context"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type CustomEmojisController struct {
	BaseController
	helpers.EmojiHelper
	canAdd bool
}

var emojiFields = params.Permit(chat.CustomEmojis.Name).Must()
var emojiFailure = web.View[helpers.EmojiHelper, string]("account/custom_emojis/error.html.grail")

var emojiIndex = web.Page("account/custom_emojis/index", (*CustomEmojisController).Index)

func (c CustomEmojisController) actions() web.Actions {
	c.Heading, c.Paths = "Custom emoji", web.Paths(c.EmojisPath())
	c.LoadViews(emojiIndex, emojiFailure)
	return web.BindActions(c, web.Methods[*CustomEmojisController]{Index: emojiIndex.Run, Show: web.WithID((*CustomEmojisController).Show), Create: (*CustomEmojisController).Create, Destroy: web.WithID((*CustomEmojisController).Destroy)})
}

func (*CustomEmojisController) Filters() web.Filters[*CustomEmojisController] {
	return web.Filters[*CustomEmojisController]{
		{Before: (*CustomEmojisController).permissions, Only: []string{"Index", "Create"}},
	}
}

func (c *CustomEmojisController) permissions(ctx context.Context) (web.Response, error) {
	allowed, err := accounts.CanAddEmoji(ctx, c.Records(), c.UserID)
	if err != nil {
		return nil, err
	}
	if !allowed && c.Request.Method == "POST" {
		return web.Head(403), nil
	}
	c.canAdd = allowed
	return nil, nil
}

type emojiList struct {
	Name, Alert   string
	Items         []chat.Emoji
	MaxSize       int
	CanAdd, Empty bool
}

func (c *CustomEmojisController) Index(ctx context.Context) (emojiList, error) {
	items, err := chat.Emojis(ctx, c.Records(), c.UserID)
	return emojiList{MaxSize: chat.EmojiLimit, Items: items, CanAdd: c.canAdd, Empty: len(items) == 0}, err
}

func (c *CustomEmojisController) Show(ctx context.Context, id int64) (web.Response, error) {
	emoji, err := chat.CustomEmojis.Find(ctx, c.Records(), id)
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		web.ServePrivate(w, c.Request, emoji.ContentType, emoji.Image)
		return nil
	}, nil
}

func (c *CustomEmojisController) Create(ctx context.Context) (web.Response, error) {
	format := c.Negotiate(web.HTML, web.TurboStream)
	if format == "" {
		return web.Head(406), nil
	}
	input, err := web.Permitted(c.Request, emojiFields)
	if err != nil {
		err = chat.ErrEmojiName
	} else {
		err = c.add(ctx, input.Name)
	}
	if message, ok := web.ValidationMessage(err, chat.ErrEmojiName, chat.ErrEmojiImage, chat.ErrEmojiSize, chat.ErrEmojiTaken); ok {
		if format == web.TurboStream {
			body, renderErr := web.Renderer(c, emojiFailure)(message)
			if renderErr != nil {
				return nil, renderErr
			}
			return web.RenderTurboStream(body, 422), nil
		}
		page, loadErr := c.Index(ctx)
		if loadErr != nil {
			return nil, loadErr
		}
		page.Name, page.Alert = input.Name, message
		return emojiIndex.Render(c, page, 422), nil
	}
	return c.moderated(c.EmojisPath(), err)
}

func (c *CustomEmojisController) add(ctx context.Context, name string) error {
	file, ok := web.SingleFile(c.Request, "custom_emoji[image]", chat.EmojiLimit)
	if !ok {
		return chat.ErrEmojiSize
	}
	if file == nil {
		return chat.ErrEmojiImage
	}
	data, err := web.ReadUpload(file)
	if err != nil {
		return err
	}
	return chat.AddEmoji(ctx, c.DB, c.UserID, name, data)
}

func (c *CustomEmojisController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	return c.moderated(c.EmojisPath(), chat.RemoveEmoji(ctx, c.DB, c.UserID, id))
}
