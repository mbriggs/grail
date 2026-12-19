package autocomplete

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/web"
)

type CustomEmojisController struct {
	controllers.ApplicationController
}

func (c CustomEmojisController) actions() web.Actions {
	index := web.Page("autocomplete/custom_emojis/index", (*CustomEmojisController).Index).WithoutLayout()
	c.LoadViews(index)
	return web.BindActions(c, web.Methods[*CustomEmojisController]{Index: index.Run}, web.HTMLOnly)
}

func (c *CustomEmojisController) Index(ctx context.Context) ([]chat.EmojiSuggestion, error) {
	return chat.EmojiSuggestions(ctx, c.DB, c.Query.Get("filter"))
}
