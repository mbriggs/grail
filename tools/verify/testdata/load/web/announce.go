package web

import (
	"context"
	"time"

	"example.org/shop/domain"
	"example.org/shop/domain/product"
	"example.org/shop/web/streams"
	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

type notice struct {
	Name        string
	ID, Started int64
}

const noticeView web.View[helper.Base, notice] = "products/_notice"

// ListProducts finishes the job, lists the product and tells its seller in one transaction.
func ListProducts(db record.DB) (job.Handler, error) {
	live, err := streams.New(db, nil)
	if err != nil {
		return job.Handler{}, err
	}
	views := web.MustLoadApplicationViews(files, "", noticeView)
	return product.Listings.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, l product.Listing) error {
		started := time.Now().UnixNano()
		row, err := domain.Products.Find(ctx, tx, l.Product)
		if err != nil {
			return err
		}
		row.Listed = true
		if _, err = domain.Products.Save(ctx, tx, row); err != nil {
			return err
		}
		return live.Notices.For(l.Seller).Append(ctx, tx, views.Snapshot(), "notices", noticeView, notice{row.Name, row.ID, started})
	}), nil
}
