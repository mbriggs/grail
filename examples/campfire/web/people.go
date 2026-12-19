package web

import (
	"context"
	"database/sql"
	"net/url"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type People struct{ PageController }

func (*People) Filters() web.Filters[*People] {
	return web.Filters[*People]{
		{Before: (*People).requireAdmin, Only: []string{"Update", "Destroy"}},
	}
}

func (c People) actions() web.Actions {
	c.Heading = "People"
	index := web.Page("people/index", (*People).Index)
	show := web.Page("people/show", web.WithID((*People).Show))
	c.Views = loadViews(index, show)
	return web.BindActions(c, web.Methods[*People]{
		Index:   index.Run,
		Show:    show.Run,
		Update:  web.WithID((*People).Update),
		Destroy: web.WithID((*People).Destroy),
	}, web.HTMLOnly)
}

func (c *People) Index(ctx context.Context) (accounts.PeoplePage, error) {
	page, err := pageNumber(c.Query)
	if err != nil {
		return accounts.PeoplePage{}, err
	}
	return c.Viewer.People(ctx, c.DB, page, page == 1)
}

func pageNumber(q url.Values) (int32, error) {
	if !q.Has("page") {
		return 1, nil
	}
	page, err := params.Scalar[int32](q["page"])
	if err != nil || page <= 0 {
		return 0, sql.ErrNoRows
	}
	return page, nil
}

type personPage struct {
	accounts.Person
	Transfer helpers.SharedLink
}

func (c *People) Show(ctx context.Context, id int64) (personPage, error) {
	person, err := c.Viewer.Person(ctx, c.DB, id)
	c.Heading = person.Name
	page := personPage{Person: person}
	if err == nil && person.CanTransfer {
		page.Transfer, err = c.TransferLink(ctx, id)
	}
	return page, err
}

func (h ApplicationHelper) AccountUserPath(id int64) string {
	return web.Paths(h.PeoplePath()).Show(id)
}

var roleFields = params.Permit(accounts.Users.Role).Must()

func (c *People) Update(ctx context.Context, id int64) (web.Response, error) {
	user, err := web.Permitted(c.Request, roleFields)
	if err != nil {
		return web.Head(400), nil
	}
	return c.moderated(editAccountPath, accounts.ChangeRole(ctx, c.DB, c.UserID, id, user.Role))
}

func (c *People) Destroy(ctx context.Context, id int64) (web.Response, error) {
	return c.moderated(editAccountPath, accounts.Deactivate(ctx, c.DB, c.UserID, id))
}

func (c *People) BanPath(id int64) string { return c.UserPath(id) + "/" + banResource }

type Bans struct{ PageController }

func (*Bans) Filters() web.Filters[*Bans] {
	return web.Filters[*Bans]{
		{Before: (*Bans).requireAdmin},
	}
}

func (c Bans) actions() web.Actions {
	return web.BindActions(c, web.Methods[*Bans]{Create: web.WithID((*Bans).Create), Destroy: web.WithID((*Bans).Destroy)}, web.HTMLOnly)
}

func (c *Bans) Create(ctx context.Context, id int64) (web.Response, error) {
	return c.set(ctx, id, true)
}

func (c *Bans) Destroy(ctx context.Context, id int64) (web.Response, error) {
	return c.set(ctx, id, false)
}

func (c *Bans) set(ctx context.Context, id int64, ban bool) (web.Response, error) {
	err := accounts.SetBan(ctx, c.DB, c.UserID, id, ban)
	return c.moderated(c.UserPath(id), err)
}

func (c *PageController) moderated(path string, err error) (web.Response, error) {
	return permissionResult(web.RedirectTo(path, 302), err)
}
