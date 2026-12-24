package items

import (
	"context"
	"errors"

	"example.com/shop/domain"
	"github.com/mbriggs/grail/web"
)

type itemDetail struct {
	domain.Item
	Deliveries  []domain.Delivery
	CanRestock  bool
	RestockPath string
}

func (c *ItemsController) Show(ctx context.Context, id int64) (itemDetail, error) {
	item, err := domain.Items.Where(domain.Items.ID.Eq(id)).Preload(domain.Items.Category).Take(ctx, c.DB)
	if err != nil {
		return itemDetail{}, err
	}
	user, err := domain.Users.Find(ctx, c.DB, c.UserID)
	if err != nil {
		return itemDetail{}, err
	}
	recent, err := domain.Deliveries.Where(domain.Deliveries.ItemID.Eq(id)).Order(domain.Deliveries.ID.Desc()).FirstN(ctx, c.DB, 5)
	return itemDetail{Item: *item, Deliveries: recent, CanRestock: user.Staff == 1, RestockPath: c.Paths.Show(id) + "/restock"}, err
}

var itemPage = web.Page("items/show", web.WithID((*ItemsController).Show)).InFrame(func(itemDetail) string { return "stock" })

func (c *ItemsController) Restock(ctx context.Context, id int64) (web.Response, error) {
	err := domain.Restock(ctx, c.DB, c.UserID, id)
	if errors.Is(err, domain.ErrStaff) {
		return web.Head(403), nil
	}
	if err != nil {
		return nil, err
	}
	if c.WantsFrame("stock") {
		return itemPage.Run(c, ctx)
	}
	return c.Redirect(c.Paths.Show(id)), nil
}
