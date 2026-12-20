package sqlite

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/report"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestProductLabels(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	shop, err := Open(ctx, filepath.Join(dir, "shop.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, shop)
	input := inventory.ProductInput{Name: "Tea & Biscuits", InventoryCount: 3}
	product, err := input.Create(ctx, shop)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "labels.sqlite")
	labels, err := OpenLabels(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := ProductLabel(ctx, labels, product)
	if err != nil || string(first) != "<strong>Tea &amp; Biscuits</strong> (3 in stock)" {
		t.Fatal(string(first), err)
	}
	if closeErr := labels.DB.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	labels, err = OpenLabels(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, labels.DB)
	typed := cache.Typed(labels, cache.Text[string]{})
	if cached, hit, getErr := typed.WithVersion("0").Get(ctx, "1"); getErr != nil || !hit || cached != string(first) {
		t.Fatal(cached, hit, getErr)
	}
	// Evict the label by FIFO age while its TTL is still live. Rendering
	// the same revision must repopulate it from the committed snapshot.
	if _, execErr := labels.DB.ExecContext(ctx, "UPDATE grail_cache_entries SET created_at=0"); execErr != nil {
		t.Fatal(execErr)
	}
	if n, pruneErr := labels.Prune(ctx, cache.Limits{MaxAge: time.Hour}, 1); pruneErr != nil || n != 1 {
		t.Fatal(n, pruneErr)
	}
	if rendered, productLabelErr := ProductLabel(ctx, labels, product); productLabelErr != nil || !bytes.Equal(rendered, first) {
		t.Fatal(string(rendered), productLabelErr)
	}
	// A damaged cache entry must not be mistaken for rendered markup.
	if setErr := labels.WithVersion("0").Set(ctx, "1", []byte("<broken>"), 0); setErr != nil {
		t.Fatal(setErr)
	}
	if repaired, productLabelErr := ProductLabel(ctx, labels, product); productLabelErr != nil || string(repaired) != string(first) {
		t.Fatal(string(repaired), productLabelErr)
	}
	input.InventoryCount = 5
	edited, err := input.Update(ctx, shop, product)
	if err != nil {
		t.Fatal(err)
	}
	next, err := ProductLabel(ctx, labels, edited)
	if err != nil || string(next) != "<strong>Tea &amp; Biscuits</strong> (5 in stock)" {
		t.Fatal(string(next), err)
	}
	if hit, err := labels.WithVersion("0").Exists(ctx, "1"); err != nil || hit {
		t.Fatal(hit, err)
	}
}

func TestLabelFormatUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "labels.db")
	original, err := OpenLabels(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, original.DB)
	product := inventory.Product{ID: 7, Name: "A & B", InventoryCount: 2}
	first, err := ProductLabel(ctx, original, product)
	if err != nil {
		t.Fatal(err)
	}

	// The second release has its own connection and writes JSON. The first
	// release learns the new reader before any process starts writing it.
	second, err := OpenLabels(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, second.DB)
	current, err := cache.Typed[string](second.Local(), nil).WithFormats(1, cache.Format[string]{ID: 0, Codec: cache.Text[string]{}})
	if err != nil {
		t.Fatal(err)
	}
	previous, err := cache.Typed(original.Local(), cache.Text[string]{}).WithFormats(0, cache.Format[string]{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	generated := 0
	ctx = cache.WithObserver(ctx, func(_ context.Context, e cache.Event) {
		if e.Kind == cache.Generate {
			generated++
		}
	})
	printer := labelPrinter{store: current}
	got, err := printer.print(ctx, product)
	if err != nil || string(first) != got || generated != 0 {
		t.Fatal(got, generated, err)
	}
	product.LockVersion++
	product.InventoryCount++
	next, err := printer.print(ctx, product)
	if err != nil || generated != 1 || !strings.Contains(next, "3 in stock") {
		t.Fatal(next, generated, err)
	}
	printer.store = previous
	rolledBack, err := printer.print(ctx, product)
	if err != nil || generated != 1 || next != rolledBack {
		t.Fatal(rolledBack, generated, err)
	}
}

func TestConcurrentProductLabel(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	labels, err := OpenLabels(ctx, filepath.Join(t.TempDir(), "labels.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, labels.DB)
	product := inventory.Product{ID: 7, Name: "Coffee"}
	var events []cache.Event
	var first []byte
	// Complete another request between this request's miss and lease claim.
	second, err := ProductLabel(cache.WithObserver(ctx, func(_ context.Context, e cache.Event) {
		events = append(events, e)
		if e.Kind == cache.Read {
			first, err = ProductLabel(ctx, labels, product)
			if err != nil {
				t.Fatal(err)
			}
		}
	}), labels, product)
	if err != nil || len(first) == 0 || !bytes.Equal(first, second) {
		t.Fatal(string(first), string(second), err)
	}
	if len(events) != 2 || events[1].Kind != cache.LeaseWait || events[1].During != cache.Fetch || events[1].Hits != 1 || events[1].Stale || events[1].Failed {
		t.Fatal(events)
	}
}

func TestImportedLabel(t *testing.T) {
	t.Parallel()
	// Active Support exports of the trusted label with version: 0.to_s (US-ASCII).
	for format, data := range map[string]string{
		"7.0": "0004085b084922263c7374726f6e673e5465613c2f7374726f6e673e20283320696e2073746f636b29063a0645543049220630063b0046",
		"7.1": "001102000000000000f0bf0b000000040849220630063a0645463c7374726f6e673e5465613c2f7374726f6e673e20283320696e2073746f636b29",
	} {
		t.Run(format, func(t *testing.T) { checkImportedLabel(t, data) })
	}
}

func checkImportedLabel(t *testing.T, encoded string) {
	ctx := t.Context()
	dir := t.TempDir()
	shop, err := Open(ctx, filepath.Join(dir, "shop.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, shop)
	labels, err := OpenLabels(ctx, filepath.Join(dir, "labels.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, labels.DB)
	input := inventory.ProductInput{Name: "Tea", InventoryCount: 3}
	product, err := input.Create(ctx, shop)
	if err != nil {
		t.Fatal(err)
	}

	data, err := hex.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	view := cache.Typed(labels, cache.Text[string]{})
	entry, err := cache.DecodeRailsString(data, view.MaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	if ok, importErr := view.WithVersion("0").Import(ctx, "1", entry, nil); !ok || importErr != nil {
		t.Fatal(ok, importErr)
	}
	loads := 0
	ctx = cache.WithObserver(ctx, func(_ context.Context, e cache.Event) {
		if e.Kind == cache.Generate {
			loads++
		}
	})
	if got, productLabelErr := ProductLabel(ctx, labels, product); productLabelErr != nil || string(got) != "<strong>Tea</strong> (3 in stock)" || loads != 0 {
		t.Fatal(string(got), productLabelErr, loads)
	}
	input.InventoryCount = 7
	edited, err := input.Update(ctx, shop, product)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ProductLabel(ctx, labels, edited); err != nil || string(got) != "<strong>Tea</strong> (7 in stock)" || loads != 1 {
		t.Fatal(string(got), err, loads)
	}
	if ok, err := view.Import(ctx, "1", entry, nil); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestBusyProductLabel(t *testing.T) {
	t.Parallel()
	var warnings []report.Event
	ctx := report.WithSubscriber(t.Context(), "labels", func(_ context.Context, e report.Event) { warnings = append(warnings, e) })
	path := filepath.Join(t.TempDir(), "labels.db")
	labels, err := OpenLabels(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, labels.DB)
	writer, err := OpenLabels(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, writer.DB)
	if _, execErr := labels.DB.ExecContext(ctx, "PRAGMA busy_timeout=0"); execErr != nil {
		t.Fatal(execErr)
	}
	old := inventory.Product{ID: 7, Name: "Coffee", InventoryCount: 2}
	if _, productLabelErr := ProductLabel(ctx, labels, old); productLabelErr != nil {
		t.Fatal(productLabelErr)
	}
	tx, err := writer.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	product := old
	product.LockVersion++
	product.Name = "Tea & biscuits"
	got, err := ProductLabel(ctx, labels, product)
	if err != nil || string(got) != "<strong>Tea &amp; biscuits</strong> (2 in stock)" {
		t.Fatal(string(got), err)
	}
	if len(warnings) != 1 || warnings[0].Source != "inventory.labels" || !warnings[0].Handled || warnings[0].Severity != report.Warning {
		t.Fatal(warnings)
	}
	busy, ok := errors.AsType[*sqlite.Error](warnings[0].Err)
	if !ok || busy.Code() != sqlite3.SQLITE_BUSY {
		t.Fatal(warnings[0].Err)
	}
	if removed, err := labels.Delete(ctx, "7"); removed || err == nil {
		t.Fatal("failed invalidation hidden", removed, err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if data, err := ProductLabel(stopped, labels, product); !errors.Is(err, context.Canceled) || data != nil {
		t.Fatal(data, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, hit, err := labels.WithVersion("1").Get(ctx, "7"); err != nil || hit {
		t.Fatal(hit, err)
	}
	if next, err := ProductLabel(ctx, labels, product); err != nil || !bytes.Equal(next, got) || len(warnings) != 1 {
		t.Fatal(string(next), err, warnings)
	}
	if _, hit, err := labels.WithVersion("1").Get(ctx, "7"); err != nil || !hit {
		t.Fatal(hit, err)
	}
}

func TestConcurrentBusyLabels(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "labels.db")
	writer, err := OpenLabels(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, writer.DB)
	var stores [3]cache.SQLite
	for i := range stores {
		stores[i], err = OpenLabels(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, stores[i].DB)
		if _, execErr := stores[i].DB.ExecContext(ctx, "PRAGMA busy_timeout=0"); execErr != nil {
			t.Fatal(execErr)
		}
	}
	tx, err := writer.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	product := inventory.Product{ID: 7, Name: "Tea & biscuits", InventoryCount: 2}
	var misses, requests sync.WaitGroup
	misses.Add(len(stores))
	for i, store := range stores {
		requests.Go(func() {
			work, cancel := context.WithCancel(ctx)
			defer cancel()
			warnings := 0
			work = report.WithSubscriber(work, "labels", func(_ context.Context, event report.Event) {
				warnings++
				if busy, ok := errors.AsType[*sqlite.Error](event.Err); !ok || busy.Code() != sqlite3.SQLITE_BUSY {
					t.Error("unexpected warning", event.Err)
				}
			})
			// Hold every miss before any request tries to acquire a lease.
			ready := sync.OnceFunc(misses.Done)
			defer ready()
			var missed bool
			work = cache.WithObserver(work, func(_ context.Context, e cache.Event) {
				if e.Kind == cache.Read {
					missed = !e.Failed && e.Hits == 0
					ready()
					misses.Wait()
					if i == 0 {
						cancel() // After the shared miss, before claiming.
					}
				}
			})
			got, err := ProductLabel(work, store, product)
			if !missed {
				t.Errorf("request %d did not miss", i)
			}
			if i == 0 {
				if !errors.Is(err, context.Canceled) || got != nil || warnings != 0 {
					t.Error("canceled", string(got), err, warnings)
				}
			} else if err != nil || string(got) != "<strong>Tea &amp; biscuits</strong> (2 in stock)" || warnings != 1 {
				t.Error("fallback", string(got), err, warnings)
			}
		})
	}
	requests.Wait()
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, hit, err := writer.WithVersion("0").Get(ctx, "7"); err != nil || hit {
		t.Fatal("published during outage", hit, err)
	}
}
