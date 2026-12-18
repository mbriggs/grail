package web

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Searches struct{ ApplicationController }

func (c Searches) actions() web.Actions {
	c.Heading, c.Paths = "Search", "/searches"
	index := web.Page("searches/index", (*Searches).Index)
	c.Views = loadViews(index)
	return web.BindActions(c, web.Methods[*Searches]{
		Index:  index.Run,
		Create: (*Searches).Create,
		Custom: web.Custom[*Searches]{"Clear": (*Searches).Clear},
	}, web.HTMLOnly)
}

type results struct {
	Exit   string
	Input  string
	Query  string
	Recent []accounts.Search
	Posts  []chat.Post
}

func (c *Searches) Index(ctx context.Context) (results, error) {
	page := results{Input: c.Query.Get("q"), Exit: "/"}
	room, err := c.lastRoom(ctx)
	if err == nil {
		page.Exit = web.Paths("/rooms").Show(room)
	} else if !report.Single(err) || !errors.Is(err, sql.ErrNoRows) {
		return results{}, err
	}
	if query := chat.SearchQuery(page.Input); strings.TrimSpace(query) != "" {
		page.Query = query
	}
	page.Posts, err = chat.SearchMessages(ctx, c.DB, c.UserID, page.Query, c.Request.Host)
	if err != nil {
		return results{}, err
	}
	page.Recent, err = accounts.RecentSearches(ctx, c.DB, c.UserID)
	return page, err
}

func (c *Searches) Create(ctx context.Context) (web.Response, error) {
	raw, err := web.FormText(c.Request, "q")
	if err != nil {
		return web.Head(400), nil
	}
	query := chat.SearchQuery(raw)
	if err := accounts.RecordSearch(ctx, c.DB, c.UserID, query); err != nil {
		return nil, err
	}
	return c.found("/searches?q=" + url.QueryEscape(query)), nil
}

func (c *Searches) Clear(ctx context.Context) (web.Response, error) {
	if err := accounts.ClearSearches(ctx, c.DB, c.UserID); err != nil {
		return nil, err
	}
	return c.found("/searches"), nil
}
