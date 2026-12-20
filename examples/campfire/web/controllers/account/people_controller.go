package account

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type PeopleController struct {
	helpers.RoomHelper
	BaseController
}

func (*PeopleController) Filters() web.Filters[*PeopleController] {
	return web.Filters[*PeopleController]{
		{Before: (*PeopleController).requireAdmin, Only: []string{"Update", "Destroy"}},
	}
}

func (c PeopleController) actions() web.Actions {
	c.Heading = "People"
	index := web.Page("account/people/index", (*PeopleController).Index).InFrame(func(p accounts.PeoplePage) string {
		return helpers.AccountHelper{}.PeopleFrame(p.Page)
	})
	show := web.Page("account/people/show", web.WithID((*PeopleController).Show))
	c.LoadViews(index, show)
	return web.BindActions(c, web.Methods[*PeopleController]{
		Index:   index.Run,
		Show:    show.Run,
		Update:  web.WithID((*PeopleController).Update),
		Destroy: web.WithID((*PeopleController).Destroy),
	}, web.HTMLOnly)
}

func (c *PeopleController) Index(ctx context.Context) (accounts.PeoplePage, error) {
	page, err := controllers.PageNumber(c.Query)
	if err != nil {
		return accounts.PeoplePage{}, err
	}
	return c.Viewer.People(ctx, c.DB, page, page == 1)
}

type personPage struct {
	Transfer helpers.SharedLink
	accounts.Person
}

func (c *PeopleController) Show(ctx context.Context, id int64) (personPage, error) {
	person, err := c.Viewer.Person(ctx, c.DB, id)
	c.Heading = person.Name
	page := personPage{Person: person}
	if err == nil && person.CanTransfer {
		page.Transfer, err = c.TransferLink(ctx, id)
	}
	return page, err
}

var roleFields = params.Permit(accounts.Users.Role).Must()

func (c *PeopleController) Update(ctx context.Context, id int64) (web.Response, error) {
	user, err := web.Permitted(c.Request, roleFields)
	if err != nil {
		return controllers.InvalidInput(err)
	}
	return c.moderated(paths.EditAccount, accounts.ChangeRole(ctx, c.DB, c.UserID, id, user.Role))
}

func (c *PeopleController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	return c.moderated(paths.EditAccount, accounts.Deactivate(ctx, c.DB, c.UserID, id))
}

func (c *PeopleController) BanPath(id int64) string { return c.UserPath(id) + "/" + banResource }
