package web

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type EmojiSuggestions struct{ ApplicationController }

func (c EmojiSuggestions) actions() web.Actions {
	index := web.Page("emojis/suggestions", (*EmojiSuggestions).Index).WithoutLayout()
	c.Views = loadViews(index)
	return web.BindActions(c, web.Methods[*EmojiSuggestions]{Index: index.Run}, web.HTMLOnly)
}

func (c *EmojiSuggestions) Index(ctx context.Context) ([]domain.EmojiSuggestion, error) {
	return domain.EmojiSuggestions(ctx, c.DB, c.Request.URL.Query().Get("filter"))
}

type UserSuggestions struct{ ApplicationController }

const mentionPrompt web.View[*UserSuggestions, []domain.Suggestion] = "mentions/index.html.grail"

func (c UserSuggestions) actions() web.Actions {
	c.Views = loadViews(mentionPrompt)
	return web.BindActions(c, web.Methods[*UserSuggestions]{Index: (*UserSuggestions).Index})
}

func (c *UserSuggestions) Index(ctx context.Context) (web.Response, error) {
	format := c.Negotiate(web.HTML, web.JSON)
	if format == "" {
		return web.Head(406), nil
	}
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return web.Head(400), nil
	}
	query := q.Get("filter")
	if strings.TrimSpace(query) == "" {
		query = q.Get("query")
	}
	number, err := pageNumber(q)
	if err != nil {
		return nil, err
	}
	search := domain.UserSearch{Query: query, Page: number, Count: format == web.JSON}
	if q.Has("room_id") {
		room, invalid := params.Scalar[int64](q["room_id"])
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
		q.Set("page", strconv.FormatInt(int64(number)+1, 10))
		c.Header().Set("Link", "<"+c.AbsoluteURL(c.Request.URL.Path)+"?"+q.Encode()+`>; rel="next"`)
	}
	return web.RenderJSON(page.Users, 200), nil
}
