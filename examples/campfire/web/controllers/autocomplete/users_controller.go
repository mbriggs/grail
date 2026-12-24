package autocomplete

import (
	"context"
	"maps"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type UsersController struct {
	format string
	controllers.ApplicationController
}

const mentionPrompt web.View[*UsersController, []chat.Suggestion] = "autocomplete/users/index.html.grail"

func (c UsersController) actions() web.Actions {
	if c.format != web.JSON {
		c.LoadViews(mentionPrompt.WithoutLayout())
	}
	return web.BindActions(c, web.Methods[*UsersController]{Index: (*UsersController).Index})
}

func roomFilter(ids []string) (int64, bool) {
	id, err := params.Scalar[int64](ids)
	return id, err == nil && id > 0
}

func (c *UsersController) Index(ctx context.Context) (web.Response, error) {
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
		room, ok := roomFilter(ids)
		if !ok {
			return web.Head(404), nil
		}
		search.RoomID = room
	}
	page, err := search.Suggestions(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	if format == web.HTML {
		return web.Render(c, mentionPrompt, page.Users, 200), nil
	}
	c.Header().Set("X-Total-Count", strconv.FormatInt(page.Total, 10))
	if page.More {
		next := maps.Clone(q)
		next.Set("page", strconv.FormatInt(int64(number)+1, 10))
		c.Header().Set("Link", "<"+c.AbsoluteURL(c.Request.URL.Path)+"?"+next.Encode()+`>; rel="next"`)
	}
	return web.RenderJSON(page.Users, 200), nil
}
