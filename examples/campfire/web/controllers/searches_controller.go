package controllers

import (
	"context"
	"html/template"
	"net/url"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

type SearchesController struct {
	helpers.MessageHelper
	helpers.RoomHelper
	ApplicationController
}

var searchCard = web.Fragment[helpers.MessageHelper, chat.Post]{Entry: "searches/_result.html.grail", Revision: "once/search/v1"}

func (c *SearchesController) SearchCards(posts []chat.Post) (template.HTML, error) {
	return helpers.RenderCards(c, searchCard, posts)
}

func (c SearchesController) actions() web.Actions {
	c.Heading = "Search"
	index := web.Page("searches/index", (*SearchesController).Index).WithLayout("layouts/rooms")
	c.LoadViews(index, searchCard)
	return web.BindActions(c, web.Methods[*SearchesController]{
		Index:  index.Run,
		Create: (*SearchesController).Create,
		Custom: web.Custom[*SearchesController]{"Clear": (*SearchesController).Clear},
	}, web.HTMLOnly)
}

type results struct {
	Exit   string
	Input  string
	Query  string
	Recent []accounts.Search
	Posts  []chat.Post
}

func (c *SearchesController) Index(ctx context.Context) (results, error) {
	exit, err := c.BackToRoom(ctx)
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
	page.Recent, err = accounts.RecentSearches(ctx, c.Records(), c.UserID)
	return page, err
}

func (c *SearchesController) Create(ctx context.Context) (web.Response, error) {
	raw, err := web.ParamText(c.Request, "q")
	if err != nil {
		return web.InvalidInput(err)
	}
	query := chat.SearchQuery(raw)
	if err := accounts.RecordSearch(ctx, c.Records(), c.UserID, query); err != nil {
		return nil, err
	}
	return c.Redirect(searchPath+"?q="+url.QueryEscape(query), 302), nil
}

func (c *SearchesController) Clear(ctx context.Context) (web.Response, error) {
	if err := accounts.ClearSearches(ctx, c.Records(), c.UserID); err != nil {
		return nil, err
	}
	return c.Redirect(searchPath, 302), nil
}

const (
	searchResource = paths.Searches
	searchPath     = "/" + searchResource
	clearSearches  = "clear"
)

func (c SearchesController) Register(root web.Routes) {
	actions := c.actions()
	search := root.Resources(searchResource, "id", actions)
	search.Collection("DELETE", clearSearches, actions.Custom("Clear"))
}

func (*SearchesController) ClearSearchesPath() string { return searchPath + "/" + clearSearches }
