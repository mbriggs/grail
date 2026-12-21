package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/report"
)

func TestLabelMaintenance(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "labels.db")
		open := func() cache.Store {
			s, err := OpenLabels(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { testcases.Close(t, s) })
			return s
		}
		store, writer := open(), open()
		exec := func(q string) {
			if _, err := store.DB.Exec(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}
		exec("PRAGMA busy_timeout=0")
		printLabel := func(id int64) {
			if _, err := ProductLabel(t.Context(), writer, inventory.Product{ID: id, Name: "Tea"}); err != nil {
				t.Fatal(err)
			}
		}
		for i := range 9 {
			printLabel(int64(i + 1))
		}
		exec("UPDATE grail_cache_entries SET expires_at=0")
		tx, err := labelPool(t, writer).BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Rollback(t, tx)
		var warnings []report.Event
		var pages []int64
		ctx := report.WithSubscriber(t.Context(), "maintenance", func(_ context.Context, e report.Event) { warnings = append(warnings, e) })
		ctx = cache.WithObserver(ctx, func(_ context.Context, e cache.Event) {
			if e.Kind == cache.Prune && !e.Failed {
				pages = append(pages, e.Affected)
			}
		})
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- MaintainLabels(ctx, store, 2) }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("writer stopped maintenance: %v", err)
		default:
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		printLabel(10)
		time.Sleep(time.Second)
		synctest.Wait()
		if !slices.Equal(pages, []int64{2, 2, 2, 2}) {
			t.Fatal(pages)
		}
		printLabel(11)
		time.Sleep(time.Second)
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if !slices.Equal(pages, []int64{2, 2, 2, 2, 1}) || len(warnings) != 1 || warnings[0].Source != "inventory.labels.maintenance" {
			t.Fatal(pages, warnings)
		}
		for _, k := range []string{"10", "11"} {
			if hit, err := store.WithVersion("0").Exists(t.Context(), k); err != nil || !hit {
				t.Fatal(k, hit, err)
			}
		}
	})
}
