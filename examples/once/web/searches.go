package web

import (
	"context"
	"net/url"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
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
	Query  string
	Recent []domain.Search
	Posts  []domain.Post
}

func (r results) Count() int      { return len(r.Posts) }
func (r results) HasRecent() bool { return len(r.Recent) > 0 }

func (c *Searches) Index(ctx context.Context) (results, error) {
	page := results{Query: c.Request.URL.Query().Get("q")}
	var err error
	page.Posts, err = domain.SearchMessages(ctx, c.DB, c.UserID, page.Query, c.Request.Host)
	if err != nil {
		return results{}, err
	}
	page.Recent, err = domain.RecentSearches(ctx, c.DB, c.UserID)
	return page, err
}

func (c *Searches) Create(ctx context.Context) (web.Response, error) {
	raw, err := params.Scalar[string](c.Request.PostForm["q"])
	if err != nil {
		return web.Head(400), nil
	}
	query := domain.SearchQuery(raw)
	if err := domain.RecordSearch(ctx, c.DB, c.UserID, query); err != nil {
		return nil, err
	}
	return c.found("/searches?q=" + url.QueryEscape(query)), nil
}

func (c *Searches) Clear(ctx context.Context) (web.Response, error) {
	if err := domain.ClearSearches(ctx, c.DB, c.UserID); err != nil {
		return nil, err
	}
	return c.found("/searches"), nil
}
