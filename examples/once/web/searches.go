package web

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/web"
)

const searchBytes = 1024

type Searches struct{ ApplicationController }

var searchCard = web.Fragment[ApplicationHelper, chat.Post]{Entry: "searches/_result.html.grail", Revision: "once/search/v1"}

func (c *Searches) SearchCards(posts []chat.Post) (template.HTML, error) {
	return searchCard.Collection(c.ViewSnapshot(), messageCards, posts, chat.Post.PresentationKey)
}

func (*Searches) Filters() web.Filters[*Searches] {
	return web.Filters[*Searches]{{Before: (*Searches).validateQuery, Only: []string{"Index", "Create"}}}
}

// Bound the original input before replacing punctuation or building FTS terms.
func (c *Searches) validateQuery(context.Context) (web.Response, error) {
	values := c.Query
	if c.Request.Method == http.MethodPost {
		values = c.Request.PostForm
	}
	if len(values["q"]) > 1 {
		return web.Head(400), nil
	}
	if len(values.Get("q")) > searchBytes {
		return web.RenderText(fmt.Sprintf("Search queries can be at most %d bytes.", searchBytes), 422), nil
	}
	return nil, nil
}

func (c Searches) actions() web.Actions {
	c.Heading = "Search"
	index := web.Page("searches/index", (*Searches).Index).WithLayout("layouts/rooms")
	c.Views = loadViews(index, searchCard)
	return web.BindActions(c, web.Methods[*Searches]{
		Index:  index.Run,
		Create: (*Searches).Create,
		Custom: web.Custom[*Searches]{"Clear": (*Searches).Clear},
	}, web.HTMLOnly)
}

type results struct {
	Exit   string
	Input  string
	Limit  int
	Query  string
	Recent []accounts.Search
	Posts  []chat.Post
}

func (c *Searches) Index(ctx context.Context) (results, error) {
	exit, err := c.backToRoom(ctx)
	if err != nil {
		return results{}, err
	}
	page := results{Input: c.Query.Get("q"), Exit: exit, Limit: searchBytes}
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
	return web.RedirectTo("/searches?q="+url.QueryEscape(query), 302), nil
}

func (c *Searches) Clear(ctx context.Context) (web.Response, error) {
	if err := accounts.ClearSearches(ctx, c.DB, c.UserID); err != nil {
		return nil, err
	}
	return web.RedirectTo("/searches", 302), nil
}
