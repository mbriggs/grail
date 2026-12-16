package sqlite

import (
	"context"
	"errors"
	"html/template"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/report"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// OpenLabels uses a separate file for disposable rendered labels.
// Close the returned store's DB when the application stops.
func OpenLabels(ctx context.Context, path string) (cache.SQLite, error) {
	db, err := openFile(ctx, path, cache.SQLiteMigrations())
	if err != nil {
		return cache.SQLite{}, err
	}
	return cache.SQLite{DB: db, Namespace: "labels:v2"}, nil
}

// LabelCache supplies a fresh view for one request, whether labels live in
// one SQLite file or several.
type LabelCache interface {
	Local() cache.Local
}

var label = template.Must(template.New("label").Parse(`<strong>{{.Name}}</strong> ({{.InventoryCount}} in stock)`))

// ProductLabel renders a committed product snapshot. The namespace tracks
// template changes and the lock version tracks changes to product data.
func ProductLabel(ctx context.Context, store LabelCache, product inventory.Product) ([]byte, error) {
	printer := labelPrinter{store: cache.Typed(store.Local(), cache.Text[string]{})}
	html, err := printer.print(ctx, product)
	if err != nil {
		return nil, err
	}
	return []byte(html), nil
}

// One busy cache writer should cost at most one failed fetch per sheet.
type labelPrinter struct {
	store cache.Values[string]
	busy  bool
}

func (p *labelPrinter) print(ctx context.Context, product inventory.Product) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	key := strconv.FormatInt(product.ID, 10)
	revision := strconv.FormatInt(product.LockVersion, 10)
	render := func(context.Context) (string, error) {
		var buf strings.Builder
		if err := label.Execute(&buf, product); err != nil {
			return "", err
		}
		return buf.String(), nil
	}
	if p.busy {
		return render(ctx)
	}
	html, err := p.store.WithVersion(revision).Fetch(ctx, key, cache.FetchOptions{TTL: time.Hour}, render)
	// This renderer is pure and the product is already loaded. A failed
	// cache write may follow a successful render, so only repeat safe work.
	if labelBusy(err) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		report.Send(ctx, err, report.Options{Source: "inventory.labels"})
		p.busy = true
		return render(ctx)
	}
	return html, err
}

func labelBusy(err error) bool {
	dbErr, ok := errors.AsType[*sqlite.Error](err)
	return ok && report.Single(err) && dbErr.Code()&255 == sqlite3.SQLITE_BUSY
}

// MaintainLabels clears expired labels between print runs. Cancel ctx
// and wait for it to return before closing the store.
func MaintainLabels(ctx context.Context, store cache.SQLite, batch int) error {
	sweep := cache.Maintenance{Batch: batch, MaxBatches: 4, Interval: time.Second, Retry: func(err error) bool {
		if !labelBusy(err) {
			return false
		}
		report.Send(ctx, err, report.Options{Source: "inventory.labels.maintenance"})
		return true
	}}
	return sweep.Run(ctx, store.Prune)
}
