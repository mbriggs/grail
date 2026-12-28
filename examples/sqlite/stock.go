package sqlite

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/mail"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
)

const Labels job.Queue[StockChange] = "inventory.labels"

const StockTopic = "inventory:stock"

type StockChange struct {
	ProductID int64 `json:"product_id"`
	Count     int64 `json:"count"`
	Revision  int64 `json:"revision"`
}

// Stock configures the payload policy used for both
// reading and publishing its stock changes. Nil selects plaintext.
type Stock struct {
	Encryption *cable.Encryption
	// OnChange refreshes an in-process display after a committed change.
	OnChange func(StockChange)
	// LabelAt schedules a label with each change. Nil disables printing.
	// A pointer to a zero time requests immediate delivery.
	LabelAt *time.Time
}

type stockLog interface {
	cable.Reader
	Broadcast(context.Context, string, []byte) (int64, error)
}

func (s Stock) log(db cable.Log) stockLog {
	if s.Encryption != nil {
		return db.Encrypted(*s.Encryption)
	}
	return db
}

func (s Stock) Feed(db record.DB) *cable.Listener {
	return &cable.Listener{Source: s.log(cable.Log{DB: db})}
}

// StockFeed serves all live displays in this process.
func StockFeed(db record.DB) *cable.Listener {
	return Stock{}.Feed(db)
}

// UpdateStock publishes the new count in the same transaction as the edit.
func UpdateStock(ctx context.Context, db record.DB, product inventory.Product, count int64) (inventory.Product, error) {
	return Stock{}.Update(ctx, db, product, count)
}

func (s Stock) Update(ctx context.Context, db record.DB, product inventory.Product, count int64) (inventory.Product, error) {
	return record.Transaction(ctx, db, func(tx record.Tx) (inventory.Product, error) {
		return s.update(ctx, tx, product, count)
	})
}

func (s Stock) update(ctx context.Context, tx record.Tx, product inventory.Product, count int64) (inventory.Product, error) {
	input := inventory.ProductInput{Name: product.Name, InventoryCount: count}
	updated, err := input.Update(ctx, tx, product)
	if err != nil || !inventory.Products.Diff(&product, &updated).Changed(inventory.Products.InventoryCount) {
		return updated, err
	}
	return s.publish(ctx, tx, updated)
}

// Adjust applies a relative count, including a sale or a shipment, without
// reading a potentially stale product. The table enforces inventory bounds.
func (s Stock) Adjust(ctx context.Context, db record.DB, id, delta int64) (inventory.Product, error) {
	if delta == 0 {
		return inventory.Product{}, errors.New("stock adjustment must be nonzero")
	}
	return record.Transaction(ctx, db, func(tx record.Tx) (inventory.Product, error) {
		p := inventory.Products
		updated, err := inventory.Products.UpdateCounters(ctx, tx, id, record.Add(p.InventoryCount, delta), record.Touch(p.UpdatedAt))
		if err != nil {
			return inventory.Product{}, err
		}
		return s.publish(ctx, tx, updated)
	})
}

func (s Stock) publish(ctx context.Context, tx record.Tx, updated inventory.Product) (inventory.Product, error) {
	change := StockChange{updated.ID, updated.InventoryCount, updated.LockVersion}
	payload, err := json.Marshal(change)
	if err != nil {
		return inventory.Product{}, err
	}
	if _, err = s.log(cable.Log{DB: tx}).Broadcast(ctx, StockTopic, payload); err != nil {
		return inventory.Product{}, err
	}
	if s.LabelAt != nil {
		if enqueueAtErr := Labels.EnqueueWith(ctx, tx, change, job.Options{At: *s.LabelAt}); enqueueAtErr != nil {
			return inventory.Product{}, enqueueAtErr
		}
	}
	if s.OnChange != nil {
		err = tx.AfterCommit(func() { s.OnChange(change) })
	}
	return updated, err
}

// ReprintLabels snapshots the selected products in staff selection order.
// Duplicate IDs print once. A missing product rejects the whole run.
func ReprintLabels(ctx context.Context, tx record.Tx, ids []int64, opts job.Options) error {
	keys := make([]record.Key[inventory.Product], len(ids))
	for i, id := range ids {
		keys[i] = inventory.Products.Key(id)
	}
	products, err := inventory.Products.FindMany(ctx, tx, keys...)
	if err != nil {
		return err
	}
	labels := make([]StockChange, len(products))
	for i, p := range products {
		labels[i] = StockChange{p.ID, p.InventoryCount, p.LockVersion}
	}
	return Labels.EnqueueAllWith(ctx, tx, labels, opts)
}

// PrintRequest accepts a staff reprint only for the revision on screen.
// Read the count under the same writer lock as the enqueue.
func PrintRequest() job.Producer[StockChange] {
	return Labels.WithEnqueueHook(shelfLabel(true))
}

// ShelfLabels refreshes a recurring label from current stock. A sold-out
// product skips this run and can print again after a restock.
func ShelfLabels() job.ScheduledProducer {
	return Labels.WithEnqueueHook(shelfLabel(false)).Scheduled()
}

func shelfLabel(checkRevision bool) job.Hook[job.Entry[StockChange]] {
	return func(ctx context.Context, tx record.Tx, e *job.Entry[StockChange], next job.Next) error {
		p, err := inventory.Products.Find(ctx, tx, e.Value.ProductID)
		if err != nil {
			return err
		}
		if p.InventoryCount == 0 || checkRevision && e.Value.Revision != p.LockVersion {
			return nil
		}
		e.Value = StockChange{p.ID, p.InventoryCount, p.LockVersion}
		return next(ctx)
	}
}

// LabelReports carries a summary for staff after a print run.
const LabelReports job.Queue[job.BatchResult] = "inventory.label_reports"

// LabelReportProducer skips empty runs and puts printer failures ahead of
// routine confirmations.
func LabelReportProducer() job.CallbackProducer {
	producer := LabelReports.WithEnqueueHook(func(ctx context.Context, _ record.Tx, e *job.Entry[job.BatchResult], next job.Next) error {
		if e.Value.Total == 0 {
			return nil
		}
		if e.Value.Failed > 0 {
			e.Options.Priority = -5
		}
		return next(ctx)
	})
	return job.ForCallbacks(producer)
}

// CaptureLabelReports stores a local staff notice when the worker
// acknowledges the report. Use a separate external worker for SMTP.
func CaptureLabelReports(db record.DB, staff string) (job.Poll, error) {
	return LabelReports.HandleTx(func(ctx context.Context, tx record.Tx, id int64, r job.BatchResult) error {
		return deliveries.Capture(ctx, tx, id, mailer.Message{
			To: []mail.Address{{Address: staff}}, Subject: fmt.Sprintf("Label run %d", r.ID),
			Body: fmt.Sprintf("%d printed, %d failed.", r.Completed, r.Failed),
		})
	}).Poll(db)
}

// SheetOrder keeps one reference per copy. Unlike a stock change, a sheet
// should reflect the latest inventory when the printer comes back online.
type SheetOrder []job.Reference[inventory.Product, int64]

const Sheets job.Queue[SheetOrder] = "inventory.sheets"

// ReprintSheet prints a shelf's sheet again after a stock change in tx. A sheet that still
// waits to print will show the change too, so ten quick changes need no ten sheets.
func ReprintSheet(ctx context.Context, tx record.Tx, shelf string, order SheetOrder) error {
	return Sheets.EnqueueWith(ctx, tx, order, job.Options{
		Concurrency: job.Concurrency{Key: shelf, OnConflict: job.DiscardIfWaiting},
	})
}

// SheetPrinter resolves all products in one read before external printing.
// Discard the whole order if a selected product has been removed.
func SheetPrinter(shop record.DB) job.Runner[SheetOrder] {
	return job.Runner[SheetOrder]{
		Queue: Sheets,
		Resolve: func(ctx context.Context, tx record.Tx, order *SheetOrder) error {
			db := shop
			if tx != nil {
				db = tx
			}
			return job.ResolveMany(*order, func(ids []int64) (map[int64]*inventory.Product, error) {
				products, err := inventory.Products.Where(inventory.Products.ID.In(ids...)).All(ctx, db)
				if err != nil {
					return nil, err
				}
				found := make(map[int64]*inventory.Product, len(products))
				for i := range products {
					found[products[i].ID] = &products[i]
				}
				return found, nil
			})
		},
		Rules: []job.Rule[SheetOrder]{{Discard: true, Match: func(err error) bool { return errors.Is(err, job.ErrRecordNotFound) }}},
	}
}
