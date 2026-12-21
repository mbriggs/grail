package sqlitejob

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestReportValueRetry(t *testing.T) {
	t.Parallel()
	type report struct {
		Days  testcases.Range[string]
		Price json.Number
	}
	data, err := os.ReadFile("../testdata/report_values.json")
	mustOK(t, err)
	var cases []report
	mustOK(t, json.Unmarshal(data, &cases))
	// Labels for the five stored sales in each fixture, in date order.
	want := []string{"ABCD", "AB", "A", "DE", "ABC", "D"}
	if len(cases) != len(want) {
		t.Fatal(len(cases))
	}
	ctx := t.Context()
	db, other := openQueue(t)
	_, err = db.ExecContext(ctx, `
CREATE TABLE sales(day TEXT PRIMARY KEY, label TEXT NOT NULL) STRICT;
INSERT INTO sales VALUES ('1900-03-01','A'),('2000-02-29','B'),('2024-02-28','C'),('2024-02-29','D'),('2024-03-01','E');
CREATE TABLE reports(id INTEGER PRIMARY KEY, labels TEXT NOT NULL, price TEXT NOT NULL) STRICT;`)
	mustOK(t, err)
	const q Queue[report] = "sales"
	stop := errors.New("printer offline")
	for i, tc := range cases {
		mustOK(t, q.Submit(ctx, sqlite.Wrap(db), tc))
		var calls int
		var id int64
		handle := func(ctx context.Context, tx record.Tx, key int64, r report) error {
			calls++
			if !reflect.DeepEqual(r, tc) {
				t.Fatalf("case %d: changed arguments %+v", i, r)
			}
			for _, bound := range []*string{r.Days.Begin, r.Days.End} {
				if bound != nil {
					if _, err := time.Parse(time.DateOnly, *bound); err != nil {
						return err
					}
				}
			}
			_, err := tx.Exec(ctx, `INSERT INTO reports
 SELECT ?1, group_concat(label, '' ORDER BY day), ?2 FROM sales
 WHERE (?3 IS NULL OR day >= ?3)
 AND (?4 IS NULL OR day < ?4 OR (NOT ?5 AND day = ?4))`,
				key, r.Price.String(), r.Days.Begin, r.Days.End, r.Days.ExcludeEnd)
			if err != nil {
				return err
			}
			if calls == 1 {
				id = key
				// A failed attempt cannot edit the durable arguments.
				if r.Days.End != nil {
					*r.Days.End = "1900-01-01"
				} else {
					*r.Days.Begin = "1900-01-01"
				}
				return stop
			}
			if key != id {
				t.Fatalf("job ID changed from %d to %d", id, key)
			}
			return nil
		}
		runner := Runner[report]{Queue: q, Attempts: 1}
		if worked, err := runner.HandleTx(handle).mustPoll(t, db)(ctx); !worked || !errors.Is(err, stop) {
			t.Fatal(worked, err)
		}
		var n int
		mustOK(t, other.QueryRowContext(ctx, "SELECT count(*) FROM reports WHERE id=?", id).Scan(&n))
		failures, err := q.Failures(ctx, sqlite.Wrap(other), 0, 2)
		mustOK(t, err)
		if n != 0 || len(failures) != 1 || failures[0].JobID != id {
			t.Fatal(n, failures)
		}
		if ok, err := q.Retry(ctx, sqlite.Wrap(other), failures[0].FailureID); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if worked, err := q.HandleTx(handle).mustPoll(t, other)(ctx); !worked || err != nil || calls != 2 {
			t.Fatal(worked, err, calls)
		}
		var labels, price string
		mustOK(t, db.QueryRowContext(ctx, "SELECT labels,price FROM reports WHERE id=?", id).Scan(&labels, &price))
		if labels != want[i] || price != tc.Price.String() {
			t.Fatalf("case %d: got %s at %s, want %s at %s", i, labels, price, want[i], tc.Price)
		}
	}
}

// Old or malformed payloads must never silently widen a report to all sales.
func TestInvalidStoredRangeParks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[testcases.Range[string]] = "sales"
	for _, raw := range []string{
		`{"end":"2024-02-29","exclude_end":true}`,
		`{"begin":"2024-02-29","exclude_end":false}`,
		`{"begin":null,"end":"2024-02-29"}`,
	} {
		mustOK(t, Queue[json.RawMessage](q).Submit(ctx, sqlite.Wrap(db), json.RawMessage(raw)))
		worked, err := q.Handle(func(context.Context, int64, testcases.Range[string]) error {
			t.Error("incomplete bounds reached handler", raw)
			return nil
		}).mustPoll(t, other)(ctx)
		if !worked || !errors.Is(err, job.ErrInvalidPayload) {
			t.Fatal(worked, err)
		}
	}
	failures, err := q.Failures(ctx, sqlite.Wrap(db), 0, 4)
	mustOK(t, err)
	if len(failures) != 3 {
		t.Fatal(failures)
	}
	for _, f := range failures {
		if f.Attempts != 1 {
			t.Fatal(f)
		}
	}
}
