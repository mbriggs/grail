package web

import (
	"context"
	"net/http"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type CustomEmojis struct {
	ApplicationController
	canAdd bool
}

const emojiPath = "/account/custom_emojis"

var emojiFields = params.Permit(domain.CustomEmojis.Name).Must()
var emojiFailure = web.View[ApplicationHelper, string]("emojis/error.html.grail")

func (c CustomEmojis) actions() web.Actions {
	c.Heading, c.Paths = "Custom emoji", emojiPath
	index := web.Page("emojis/index", (*CustomEmojis).Index)
	c.Views = loadViews(index, emojiFailure)
	return web.BindActions(c, web.Methods[*CustomEmojis]{Index: index.Run, Show: (*CustomEmojis).Show, Create: (*CustomEmojis).Create, Destroy: (*CustomEmojis).Destroy})
}

func (*CustomEmojis) Filters() web.Filters[*CustomEmojis] {
	return web.Filters[*CustomEmojis]{{Before: (*CustomEmojis).permissions, Only: []string{"Index", "Create"}}}
}

func (c *CustomEmojis) permissions(ctx context.Context) (web.Response, error) {
	allowed, err := domain.CanAddEmoji(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	if !allowed && c.Request.Method == "POST" {
		return status(403), nil
	}
	c.canAdd = allowed
	return nil, nil
}

type emojiList struct {
	Items         []domain.Emoji
	CanAdd, Empty bool
	Name, Alert   string
}

func (c *CustomEmojis) Index(ctx context.Context) (emojiList, error) {
	items, err := domain.Emojis(ctx, c.DB, c.UserID)
	return emojiList{Items: items, CanAdd: c.canAdd, Empty: len(items) == 0}, err
}

func (c *CustomEmojis) Show(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	emoji, err := domain.CustomEmojis.Find(ctx, c.DB, id)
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

func (c *CustomEmojis) Create(ctx context.Context) (web.Response, error) {
	c.Header().Add("Vary", "Accept")
	format := web.Negotiate(c.Request, web.HTML, web.TurboStream)
	if format == "" {
		return status(406), nil
	}
	input, err := web.Permitted(c.Request, emojiFields)
	if err != nil {
		err = domain.ErrEmojiName
	} else {
		err = c.add(ctx, input.Name)
	}
	switch err {
	case domain.ErrEmojiName, domain.ErrEmojiImage, domain.ErrEmojiSize, domain.ErrEmojiTaken:
		if format == web.TurboStream {
			return func(w http.ResponseWriter) error {
				w.Header().Set("Content-Type", web.TurboStream+"; charset=utf-8")
				w.WriteHeader(422)
				return emojiFailure.Execute(w, c.ViewSnapshot(), ApplicationHelper{}, err.Error())
			}, nil
		}
		page, loadErr := c.Index(ctx)
		if loadErr != nil {
			return nil, loadErr
		}
		page.Name, page.Alert = input.Name, err.Error()
		return web.Render(c, "emojis/index", page, 422), nil
	default:
		return c.moderated(emojiPath, err)
	}
}

func (c *CustomEmojis) add(ctx context.Context, name string) error {
	file, ok := web.SingleFile(c.Request, "custom_emoji[image]", domain.EmojiLimit)
	if !ok {
		return domain.ErrEmojiSize
	}
	if file == nil {
		return domain.ErrEmojiImage
	}
	data, err := web.ReadUpload(file)
	if err != nil {
		return err
	}
	return domain.AddEmoji(ctx, c.DB, c.UserID, name, data)
}

func (c *CustomEmojis) Destroy(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	return c.moderated(emojiPath, domain.RemoveEmoji(ctx, c.DB, c.UserID, id))
}
