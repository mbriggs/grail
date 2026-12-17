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

type People struct {
	ApplicationController
	target int64
}

func (*People) Filters() web.Filters[*People] {
	return web.Filters[*People]{
		{Before: (*People).requireAdmin, Only: []string{"Update", "Destroy"}},
		{Before: (*People).setTarget, Except: []string{"Index"}},
	}
}

func (c *People) setTarget(context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	c.target = id
	return nil, err
}

func (c People) actions() web.Actions {
	c.Heading, c.Paths = "People", "/"
	index := web.Page("people/index", (*People).Index).WithLayout("layouts/panel")
	show := web.Page("people/show", (*People).Show).WithLayout("layouts/panel")
	c.Views = loadViews(index, show)
	return web.BindActions(c, web.Methods[*People]{Index: index.Run, Show: show.Run, Update: (*People).Update, Destroy: (*People).Destroy}, web.HTMLOnly)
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

type personPage struct {
	domain.Person
	Transfer string
}

func (c *People) Show(ctx context.Context) (personPage, error) {
	person, err := domain.PersonFor(ctx, c.DB, c.UserID, c.target)
	c.Heading = person.Name
	page := personPage{Person: person}
	if err == nil && c.Administrator && !person.Banned {
		page.Transfer, err = c.transfer(ctx, c.target)
	}
	return page, err
}

func (ApplicationHelper) AccountUserPath(id int64) string {
	return web.Paths("/account/users").Show(id)
}

var roleFields = params.Permit(domain.Users.Role).Must()

func (c *People) Update(ctx context.Context) (web.Response, error) {
	user, err := web.Permitted(c.Request, roleFields)
	if err != nil {
		return web.Head(400), nil
	}
	return c.moderated("/account/edit", domain.ChangeRole(ctx, c.DB, c.UserID, c.target, user.Role))
}

func (c *People) Destroy(ctx context.Context) (web.Response, error) {
	return c.moderated("/account/edit", domain.Deactivate(ctx, c.DB, c.UserID, c.target))
}

func (c *People) BanPath(id int64) string { return web.Paths("/users").Show(id) + "/ban" }

type Bans struct{ ApplicationController }

func (*Bans) Filters() web.Filters[*Bans] {
	return web.Filters[*Bans]{{Before: (*Bans).requireAdmin}}
}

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
	return c.moderated(web.Paths("/users").Show(id), domain.SetBan(ctx, c.DB, c.UserID, id, ban))
}

func (c *ApplicationController) moderated(path string, err error) (web.Response, error) {
	if report.Single(err) && errors.Is(err, domain.ErrForbidden) {
		return web.Head(403), nil
	}
	if err != nil {
		return nil, err
	}
	return c.found(path), nil
}
