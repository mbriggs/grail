package web

import (
	"context"
	"maps"
	"net/url"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type EmojiSuggestions struct{ PageController }

func (c EmojiSuggestions) actions() web.Actions {
	index := web.Page("emojis/suggestions", (*EmojiSuggestions).Index).WithoutLayout()
	c.Views = loadViews(index)
	return web.BindActions(c, web.Methods[*EmojiSuggestions]{Index: index.Run}, web.HTMLOnly)
}

func (c *EmojiSuggestions) Index(ctx context.Context) ([]chat.EmojiSuggestion, error) {
	return chat.EmojiSuggestions(ctx, c.DB, c.Query.Get("filter"))
}

type UserSuggestions struct {
	PageController
	format string
}

const mentionPrompt web.View[*UserSuggestions, []chat.Suggestion] = "mentions/index.html.grail"

func (c UserSuggestions) actions() web.Actions {
	if c.format != web.JSON {
		c.Views = loadViews(mentionPrompt)
	}
	return web.BindActions(c, web.Methods[*UserSuggestions]{Index: (*UserSuggestions).Index})
}

func (c *UserSuggestions) Index(ctx context.Context) (web.Response, error) {
	format := c.format
	if format == "" {
		format = c.Negotiate(web.HTML, web.JSON)
	}
	if format == "" {
		return web.Head(406), nil
	}
	q := c.Query
	query := q.Get("filter")
	if strings.TrimSpace(query) == "" {
		query = q.Get("query")
	}
	number, err := controllers.PageNumber(q)
	if err != nil {
		return nil, err
	}
	search := chat.UserSearch{Query: query, Page: number, Count: format == web.JSON}
	if ids := q["room_id"]; len(ids) > 1 || strings.TrimSpace(q.Get("room_id")) != "" {
		room, invalid := params.Scalar[int64](ids)
		if invalid != nil || room <= 0 {
			return web.Head(404), nil
		}
		search.RoomID = room
	}
	page, err := search.Suggestions(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	if format == web.HTML {
		return web.RenderView(c, mentionPrompt, page.Users, 200), nil
	}
	c.Header().Set("X-Total-Count", strconv.FormatInt(page.Total, 10))
	if page.More {
		next := make(url.Values)
		maps.Copy(next, q)
		next.Set("page", strconv.FormatInt(int64(number)+1, 10))
		c.Header().Set("Link", "<"+c.AbsoluteURL(c.Request.URL.Path)+"?"+next.Encode()+`>; rel="next"`)
	}
	return web.RenderJSON(page.Users, 200), nil
}
