package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

const Labels sqlitejob.Queue[StockChange] = "inventory.labels"

const StockTopic = "inventory:stock"

type StockChange struct {
	ProductID int64 `json:"product_id"`
	Count     int64 `json:"count"`
	Revision  int64 `json:"revision"`
}

// Stock pairs a shop connection with the payload policy used for both
// reading and publishing its stock changes. Nil selects plaintext.
type Stock struct {
	DB         *sql.DB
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

func (s Stock) log(db cable.SQLite) stockLog {
	if s.Encryption != nil {
		return db.Encrypted(*s.Encryption)
	}
	return db
}

func (s Stock) Feed() *cable.Listener {
	return (cable.Stream{Source: s.log(cable.SQLite{DB: s.DB})}).Shared()
}

// StockFeed serves all live displays in this process.
func StockFeed(db *sql.DB) *cable.Listener {
	return Stock{DB: db}.Feed()
}

// UpdateStock publishes the new count in the same transaction as the edit.
func UpdateStock(ctx context.Context, db *sql.DB, product inventory.Product, count int64) (inventory.Product, error) {
	return Stock{DB: db}.Update(ctx, product, count)
}

func (s Stock) Update(ctx context.Context, product inventory.Product, count int64) (inventory.Product, error) {
	return sqlite.Transaction(ctx, s.DB, func(tx *sqlite.Tx) (inventory.Product, error) {
		return s.update(ctx, tx, product, count)
	})
}

// UpdateIn groups an edit and its broadcast inside a larger stock operation.
// A failed broadcast rolls back this edit even if the caller continues.
func (s Stock) UpdateIn(ctx context.Context, parent *sqlite.Tx, product inventory.Product, count int64) (inventory.Product, error) {
	return sqlite.Savepoint(ctx, parent, func(tx *sqlite.Tx) (inventory.Product, error) {
		return s.update(ctx, tx, product, count)
	})
}

func (s Stock) update(ctx context.Context, tx *sqlite.Tx, product inventory.Product, count int64) (inventory.Product, error) {
	input := inventory.ProductInput{Name: product.Name, InventoryCount: count}
	updated, err := input.Update(ctx, tx, product)
	if err != nil || !inventory.Products.Diff(&product, &updated).Changed(inventory.Products.InventoryCount) {
		return updated, err
	}
	return s.publish(ctx, tx, updated)
}

// Adjust applies a relative count, including a sale or a shipment, without
// reading a potentially stale product. The table enforces inventory bounds.
func (s Stock) Adjust(ctx context.Context, id, delta int64) (inventory.Product, error) {
	if delta == 0 {
		return inventory.Product{}, errors.New("stock adjustment must be nonzero")
	}
	return sqlite.Transaction(ctx, s.DB, func(tx *sqlite.Tx) (inventory.Product, error) {
		p := inventory.Products
		updated, err := inventory.Products.UpdateCounters(ctx, tx, id, record.Add(p.InventoryCount, delta), record.Touch(p.UpdatedAt))
		if err != nil {
			return inventory.Product{}, err
		}
		return s.publish(ctx, tx, updated)
	})
}

func (s Stock) publish(ctx context.Context, tx *sqlite.Tx, updated inventory.Product) (inventory.Product, error) {
	change := StockChange{updated.ID, updated.InventoryCount, updated.LockVersion}
	payload, err := json.Marshal(change)
	if err != nil {
		return inventory.Product{}, err
	}
	if _, err = s.log(cable.SQLite{DB: tx}).Broadcast(ctx, StockTopic, payload); err != nil {
		return inventory.Product{}, err
	}
	if s.LabelAt != nil {
		if err := Labels.EnqueueAt(ctx, tx, change, *s.LabelAt); err != nil {
			return inventory.Product{}, err
		}
	}
	if s.OnChange != nil {
		err = sqlite.AfterCommit(tx, func() { s.OnChange(change) })
	}
	return updated, err
}

// ReprintLabels snapshots the selected products in staff selection order.
// Duplicate IDs print once. A missing product rejects the whole run.
func ReprintLabels(ctx context.Context, tx *sqlite.Tx, ids []int64, opts sqlitejob.Options) error {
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
func PrintRequest() sqlitejob.Producer[StockChange] {
	return sqlitejob.Producer[StockChange]{Queue: Labels, AroundEnqueue: shelfLabel(true)}
}

// ShelfLabels refreshes a recurring label from current stock. A sold-out
// product skips this run and can print again after a restock.
func ShelfLabels() sqlitejob.ScheduledProducer {
	return sqlitejob.Scheduled(Labels, shelfLabel(false))
}

func shelfLabel(checkRevision bool) sqlitejob.Hook[sqlitejob.Entry[StockChange]] {
	return func(ctx context.Context, tx *sqlite.Tx, e *sqlitejob.Entry[StockChange], next job.Next) error {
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
const LabelReports sqlitejob.Queue[job.BatchResult] = "inventory.label_reports"

// LabelReportProducer skips empty runs and puts printer failures ahead of
// routine confirmations.
func LabelReportProducer() sqlitejob.CallbackProducer {
	return sqlitejob.ForCallbacks(LabelReports, func(ctx context.Context, _ *sqlite.Tx, e *sqlitejob.Entry[job.BatchResult], next job.Next) error {
		if e.Value.Total == 0 {
			return nil
		}
		if e.Value.Failed > 0 {
			e.Options.Priority = -5
		}
		return next(ctx)
	})
}

// CaptureLabelReports stores a local staff notice when the worker
// acknowledges the report. Use a separate external worker for SMTP.
func CaptureLabelReports(db *sql.DB, staff string) job.Poll {
	return LabelReports.PollTx(db, func(ctx context.Context, tx *sqlite.Tx, id int64, r job.BatchResult) error {
		return deliveries.CaptureSQLite(ctx, tx, id, mailer.Message{
			To: []mail.Address{{Address: staff}}, Subject: fmt.Sprintf("Label run %d", r.ID),
			Body: fmt.Sprintf("%d printed, %d failed.", r.Completed, r.Failed),
		})
	})
}

// SheetOrder keeps one reference per copy. Unlike a stock change, a sheet
// should reflect the latest inventory when the printer comes back online.
type SheetOrder []job.Reference[inventory.Product, int64]

const Sheets sqlitejob.Queue[SheetOrder] = "inventory.sheets"

// SheetPrinter resolves all products in one read before external printing.
// Discard the whole order if a selected product has been removed.
func SheetPrinter(shop sqlite.DB) sqlitejob.Runner[SheetOrder] {
	return sqlitejob.Runner[SheetOrder]{
		Queue: Sheets,
		Resolve: func(ctx context.Context, tx *sqlite.Tx, order *SheetOrder) error {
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
		Rules: []sqlitejob.Rule[SheetOrder]{{Discard: true, Match: func(err error) bool { return errors.Is(err, job.ErrRecordNotFound) }}},
	}
}
