package inventory

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

type ProductSummary struct {
	ID              int64
	Name            string
	InventoryCount  int32
	SubscriberCount int64
}

// ProductSummaries includes products with no subscribers and treats search as literal text.
func ProductSummaries(ctx context.Context, db record.DB, search string) ([]ProductSummary, error) {
	q := Products.Order(Products.Name.Asc(), Products.ID.Asc())
	if search != "" {
		term := arel.EscapeLike(search)
		q = q.Where(Products.Name.ILike("%" + term + "%"))
	}
	// Count the child key so a product without subscribers contributes zero.
	q = q.Join(Products.Subscribers.Join("s").Left()).GroupBy(Products.ID)
	count := arel.Ref[*Product]("s", Subscribers.ID).Count()
	return record.Pluck(ctx, db, arel.SelectInto(q,
		arel.Into(Products.ID, func(p *ProductSummary) *int64 { return &p.ID }),
		arel.Into(Products.Name, func(p *ProductSummary) *string { return &p.Name }),
		arel.Into(Products.InventoryCount, func(p *ProductSummary) *int32 { return &p.InventoryCount }),
		arel.Into(count, func(p *ProductSummary) *int64 { return &p.SubscriberCount }),
	))
}
