package sqlitejob

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

type refusedArgument struct{ cause error }

func (v refusedArgument) MarshalJSON() ([]byte, error) { return nil, v.cause }

func TestSQLiteSerialization(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openQueue(t)
	cause := errors.New("unpermitted argument")
	v := refusedArgument{cause}
	check := func(name string, err error) {
		t.Helper()
		var marshaler *json.MarshalerError
		if !errors.Is(err, job.ErrSerialization) || !errors.Is(err, cause) || !errors.As(err, &marshaler) {
			t.Errorf("%s lost classification or cause: %v", name, err)
		}
	}
	const q Queue[refusedArgument] = "labels"
	check("enqueue", q.Enqueue(ctx, db, v))
	_, err := Recurring("daily", "@daily", q, v, Options{})
	check("recurring", err)
	_, err = Callback(Queue[job.BatchNotification[refusedArgument]]("notify"), v, Options{})
	check("callback", err)
	_, err = StartBatch(ctx, db, BatchOptions{Metadata: v}, func(*sqlite.Tx, job.BatchID) error { t.Fatal("started invalid batch"); return nil })
	check("metadata", err)
	var n int
	if scanErr := db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM grail_jobs_pending)+(SELECT count(*) FROM grail_jobs_batches)").Scan(&n); scanErr != nil || n != 0 {
		t.Fatal(n, scanErr)
	}

	// SQLite stores JSON bytes and can preserve NUL in a string.
	const text Queue[string] = "text"
	mustOK(t, text.Enqueue(ctx, db, "a\x00b"))
	var value string
	worked, err := text.Handle(func(_ context.Context, _ int64, s string) error { value = s; return nil }).mustPoll(t, db)(ctx)
	if !worked || err != nil || value != "a\x00b" {
		t.Fatal(worked, err, value)
	}
}
