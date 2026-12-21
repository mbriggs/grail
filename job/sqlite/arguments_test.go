package sqlitejob

import (
	"context"
	"encoding/json/v2"
	"errors"
	"testing"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

type refusedArgument struct{ cause error }

func (v refusedArgument) MarshalJSON() ([]byte, error) { return nil, v.cause }

func TestSQLiteSerialization(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openQueue(t)
	records := sqlite.Wrap(db)
	cause := errors.New("unpermitted argument")
	v := refusedArgument{cause}
	check := func(name string, err error) {
		t.Helper()
		var marshaler *json.SemanticError
		if !errors.Is(err, job.ErrSerialization) || !errors.Is(err, cause) || !errors.As(err, &marshaler) {
			t.Errorf("%s lost classification or cause: %v", name, err)
		}
	}
	const q Queue[refusedArgument] = "labels"
	check("enqueue", q.Submit(ctx, records, v))
	_, err := Recurring("daily", "@daily", q, v, job.Options{})
	check("recurring", err)
	_, err = Callback(Queue[job.BatchNotification[refusedArgument]]("notify"), v, job.Options{})
	check("callback", err)
	_, err = StartBatch(ctx, records, BatchOptions{Metadata: v}, func(record.Tx, job.BatchID) error { t.Fatal("started invalid batch"); return nil })
	check("metadata", err)
	var n int
	if scanErr := db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM grail_jobs_pending)+(SELECT count(*) FROM grail_jobs_batches)").Scan(&n); scanErr != nil || n != 0 {
		t.Fatal(n, scanErr)
	}

	// SQLite stores JSON bytes and can preserve NUL in a string.
	const text Queue[string] = "text"
	mustOK(t, text.Submit(ctx, records, "a\x00b"))
	var value string
	worked, err := text.Handle(func(_ context.Context, _ int64, s string) error { value = s; return nil }).mustPoll(t, db)(ctx)
	if !worked || err != nil || value != "a\x00b" {
		t.Fatal(worked, err, value)
	}
}
