package item

import (
	"context"

	"example.com/shop/domain"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

// Notice carries the name saved by one edit. It may change before delivery.
type Notice struct {
	ItemID int64
	Name   string
}

const Notices job.Queue[Notice] = "shop.item_notice"

// SaveAndNotify stores an edit and its notice in one transaction.
func (in Input) SaveAndNotify(ctx context.Context, db record.DB, id int64, version int64) (domain.Item, error) {
	return record.Transaction(ctx, db, func(tx record.Tx) (domain.Item, error) {
		row, err := in.Save(ctx, tx, id, version)
		if err != nil {
			return domain.Item{}, err
		}
		return row, Notices.Enqueue(ctx, tx, Notice{ItemID: row.ID, Name: row.Name})
	})
}
