package web

import (
	"context"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type CustomEmojis struct {
	ApplicationController
	canAdd bool
}

const emojiPath = "/account/custom_emojis"

var emojiFields = params.Permit(chat.CustomEmojis.Name).Must()
var emojiFailure = web.View[ApplicationHelper, string]("emojis/error.html.grail")

var emojiIndex = web.Page("emojis/index", (*CustomEmojis).Index)

func (c CustomEmojis) actions() web.Actions {
	c.Heading, c.Paths = "Custom emoji", emojiPath
	c.Views = loadViews(emojiIndex, emojiFailure)
	return web.BindActions(c, web.Methods[*CustomEmojis]{Index: emojiIndex.Run, Show: (*CustomEmojis).Show, Create: (*CustomEmojis).Create, Destroy: (*CustomEmojis).Destroy})
}

func (*CustomEmojis) Filters() web.Filters[*CustomEmojis] {
	return web.Filters[*CustomEmojis]{
		{Before: (*CustomEmojis).permissions, Only: []string{"Index", "Create"}},
		{Before: (*CustomEmojis).RequireID, Only: []string{"Show", "Destroy"}},
	}
}

func (c *CustomEmojis) permissions(ctx context.Context) (web.Response, error) {
	allowed, err := accounts.CanAddEmoji(ctx, c.DB, c.UserID)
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
	MaxSize       int
	Items         []chat.Emoji
	CanAdd, Empty bool
	Name, Alert   string
}

func (c *CustomEmojis) Index(ctx context.Context) (emojiList, error) {
	items, err := chat.Emojis(ctx, c.DB, c.UserID)
	return emojiList{MaxSize: chat.EmojiLimit, Items: items, CanAdd: c.canAdd, Empty: len(items) == 0}, err
}

func (c *CustomEmojis) Show(ctx context.Context) (web.Response, error) {
	emoji, err := chat.CustomEmojis.Find(ctx, c.DB, c.ResourceID)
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
	switch err {
	case chat.ErrEmojiName, chat.ErrEmojiImage, chat.ErrEmojiSize, chat.ErrEmojiTaken:
		if format == web.TurboStream {
			return web.RenderTurboView(c, emojiFailure, err.Error(), 422), nil
		}
		page, loadErr := c.Index(ctx)
		if loadErr != nil {
			return nil, loadErr
		}
		page.Name, page.Alert = input.Name, err.Error()
		return emojiIndex.Render(c, page, 422), nil
	default:
		return c.moderated(emojiPath, err)
	}
}

func (c *CustomEmojis) add(ctx context.Context, name string) error {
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

func (c *CustomEmojis) Destroy(ctx context.Context) (web.Response, error) {
	return c.moderated(emojiPath, chat.RemoveEmoji(ctx, c.DB, c.UserID, c.ResourceID))
}

type emojiProblem struct {
	Field string
	Help  translations
	Shown bool
}

func (h ApplicationHelper) EmojiProblems(message string) []emojiProblem {
	problems := []emojiProblem{
		{"type", h.EmojiTypeError(), message == chat.ErrEmojiImage.Error()},
		{"size", h.EmojiSizeError(), message == chat.ErrEmojiSize.Error()},
	}
	switch message {
	case chat.ErrEmojiName.Error():
		return append(problems, emojiProblem{"name", h.EmojiNameError(), true})
	case chat.ErrEmojiTaken.Error():
		return append(problems, emojiProblem{"name", h.EmojiTakenError(), true})
	}
	return problems
}
