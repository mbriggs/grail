package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestBulkLabelRun(t *testing.T) {
	ctx, shop := catalog(t)
	db := shop.DB
	id, err := sqlitejob.StartBatch(ctx, db, sqlitejob.BatchOptions{}, func(tx *sqlite.Tx, id job.BatchID) error {
		opts := sqlitejob.Options{Batch: id, Concurrency: job.Concurrency{Key: "printer"}}
		if err := ReprintLabels(ctx, tx, []int64{1, 100}, opts); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("missing product: %v", err)
		}
		if err := ReprintLabels(ctx, tx, []int64{2, 1, 2}, opts); err != nil {
			return err
		}
		opts.Priority = -5
		if err := ReprintLabels(ctx, tx, []int64{3}, opts); err != nil {
			return err
		}
		opts.At = time.Now().Add(time.Hour)
		return ReprintLabels(ctx, tx, []int64{2}, opts)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (Stock{DB: db}).Adjust(ctx, 1, 10); err != nil {
		t.Fatal(err)
	}
	var printed []StockChange
	poll := Labels.Poll(db, func(ctx context.Context, _ int64, v StockChange) error {
		printed = append(printed, v)
		return nil
	})
	for range 4 {
		worked, err := poll(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !worked {
			break
		}
	}
	want := []StockChange{{2, 5, 0}, {3, 0, 0}, {1, 4, 0}}
	if !slices.Equal(printed, want) {
		t.Fatalf("printed %+v want %+v", printed, want)
	}
	b, err := sqlitejob.BatchStatus(ctx, db, id)
	if err != nil || b.Total != 4 || b.Completed != 3 || b.Pending != 1 {
		t.Fatal(b, err)
	}
}
