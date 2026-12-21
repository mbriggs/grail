package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/mbriggs/grail/internal/reporttest"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

func TestReportWindows(t *testing.T) {
	t.Parallel()
	reporttest.Windows(t, func(handle reporttest.Handler) reporttest.Queue {
		ctx := t.Context()
		db := storeDB(t)
		const q job.Queue[reporttest.Window] = "stockroom.daily_products"
		if err := job.Queue[json.RawMessage](q).Submit(ctx, db, json.RawMessage(reporttest.Stored)); err != nil {
			t.Fatal(err)
		}
		poll, err := q.HandleTx(func(ctx context.Context, _ record.Tx, id int64, r reporttest.Window) error { return handle(ctx, id, r) }).Poll(db)
		if err != nil {
			t.Fatal(err)
		}
		return reporttest.Queue{Enqueue: func(r reporttest.Window) error { return q.Submit(ctx, db, r) }, Poll: poll}
	})
}
