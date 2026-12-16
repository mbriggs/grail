package web

import (
	"context"
	"database/sql"
	"errors"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type People struct{ ApplicationController }

func (c People) actions() web.Actions {
	c.Heading, c.Paths = "People", "/"
	index := web.Page("people/index", (*People).Index)
	show := web.Page("people/show", (*People).Show)
	c.Views = loadViews(index, show)
	return web.BindActions(c, web.Methods[*People]{Index: index.Run, Show: show.Run}, web.HTMLOnly)
}

func (c *People) Index(ctx context.Context) (domain.PeoplePage, error) {
	page := int32(1)
	if raw, ok := c.Request.URL.Query()["page"]; ok {
		var err error
		page, err = params.Scalar[int32](raw)
		if err != nil || page <= 0 {
			return domain.PeoplePage{}, sql.ErrNoRows
		}
	}
	return domain.People(ctx, c.DB, c.UserID, int64(page))
}

func (c *People) Show(ctx context.Context) (domain.Person, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return domain.Person{}, err
	}
	return domain.PersonFor(ctx, c.DB, c.UserID, id)
}

func (c *People) BanPath(id int64) string { return web.Paths("/users").Show(id) + "/ban" }

type Bans struct{ ApplicationController }

func (c Bans) actions() web.Actions {
	return web.BindActions(c, web.Methods[*Bans]{Create: (*Bans).Create, Destroy: (*Bans).Destroy}, web.HTMLOnly)
}

func (c *Bans) Create(ctx context.Context) (web.Response, error) { return c.set(ctx, true) }

func (c *Bans) Destroy(ctx context.Context) (web.Response, error) { return c.set(ctx, false) }

func (c *Bans) set(ctx context.Context, ban bool) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	err = domain.SetBan(ctx, c.DB, c.UserID, id, ban)
	if report.Single(err) && errors.Is(err, domain.ErrForbidden) {
		return status(403), nil
	}
	if err != nil {
		return nil, err
	}
	return c.found(web.Paths("/users").Show(id)), nil
}
