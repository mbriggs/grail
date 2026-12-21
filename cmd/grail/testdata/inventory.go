package domain

import (
	"context"
	"errors"

	queues "github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

var ErrStaff = errors.New("staff required")

const lowStock queues.Queue[int64] = "shop.low_stock"

// Both changes use a conditional versioned save. A concurrent edit rolls
// back the delivery or notification along with the count.
func Restock(ctx context.Context, db record.DB, userID, id int64) error {
	return db.Transaction(ctx, func(tx record.Tx) error {
		user, err := Users.Find(ctx, tx, userID)
		if err != nil {
			return err
		}
		if user.Staff != 1 {
			return ErrStaff
		}
		row, err := Items.Find(ctx, tx, id)
		if err != nil {
			return err
		}
		row.Quantity++
		if _, err = Items.Save(ctx, tx, row); err != nil {
			return err
		}
		_, err = Deliveries.Create(ctx, tx, Deliveries.ItemID.Set(id))
		return err
	})
}

func SellOne(ctx context.Context, db record.DB, id int64) error {
	return db.Transaction(ctx, func(tx record.Tx) error {
		row, err := Items.Find(ctx, tx, id)
		if err != nil {
			return err
		}
		if row.Quantity <= 0 {
			return errors.New("out of stock")
		}
		row.Quantity--
		if _, err = Items.Save(ctx, tx, row); err != nil {
			return err
		}
		if row.Quantity == 4 {
			return lowStock.Enqueue(ctx, tx, id)
		}
		return nil
	})
}

// Store the staff notification and acknowledge the job together.
var LowStockPoll = lowStock.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, id int64) error {
	_, err := Alerts.Create(ctx, tx, Alerts.ItemID.Set(id))
	return err
}).Poll
