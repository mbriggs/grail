package web

import (
	"context"
	"html/template"
	"net/url"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

type Searches struct{ ApplicationController }

var searchCard = web.Fragment[helpers.MessageHelper, chat.Post]{Entry: "searches/_result.html.grail", Revision: "once/search/v1"}

func (c *Searches) SearchCards(posts []chat.Post) (template.HTML, error) {
	return searchCard.Collection(c, messageCards, posts, chat.Post.PresentationKey)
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
	Query  string
	Recent []accounts.Search
	Posts  []chat.Post
}

func (c *Searches) Index(ctx context.Context) (results, error) {
	exit, err := c.backToRoom(ctx)
	if err != nil {
		return results{}, err
	}
	page := results{Input: c.Query.Get("q"), Exit: exit}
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
	raw, err := web.ParamText(c.Request, "q")
	if err != nil {
		return web.Head(400), nil
	}
	query := chat.SearchQuery(raw)
	if err := accounts.RecordSearch(ctx, c.DB, c.UserID, query); err != nil {
		return nil, err
	}
	return web.RedirectTo(searchPath+"?q="+url.QueryEscape(query), 302), nil
}

func (c *Searches) Clear(ctx context.Context) (web.Response, error) {
	if err := accounts.ClearSearches(ctx, c.DB, c.UserID); err != nil {
		return nil, err
	}
	return web.RedirectTo(searchPath, 302), nil
}
