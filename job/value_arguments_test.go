package job

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestZonedTime(t *testing.T) {
	t.Parallel()
	for _, zone := range []string{"UTC", "America/Toronto", "Asia/Kathmandu", "Europe/Paris"} {
		loc, err := time.LoadLocation(zone)
		check(t, err)
		for _, instant := range []time.Time{
			time.Date(1900, 1, 1, 0, 0, 0, 1, time.UTC),
			time.Date(2025, 11, 2, 5, 30, 0, 123456789, time.UTC),
			time.Date(2025, 11, 2, 6, 30, 0, 123456789, time.UTC),
		} {
			want := instant.In(loc)
			data, err := marshalPayload(calendar.ZonedTime{Time: want})
			check(t, err)
			var got calendar.ZonedTime
			check(t, unmarshalPayload(data, &got))
			if !got.Equal(want) || got.Location().String() != zone || !got.AddDate(0, 0, 1).Equal(want.AddDate(0, 0, 1)) {
				t.Fatal(zone, want, got, string(data))
			}
		}
	}
	for _, loc := range []*time.Location{time.FixedZone("", 1234), time.FixedZone("Local", 0), time.FixedZone("America/Toronto", 0), time.FixedZone("unknown/time", 0)} {
		if _, err := marshalPayload(calendar.ZonedTime{Time: time.Unix(0, 0).In(loc)}); !errors.Is(err, ErrSerialization) {
			t.Fatal(loc, err)
		}
	}
	for _, raw := range []string{`null`, `{"time_zone":"UTC"}`, `{"value":null,"time_zone":"UTC"}`, `{"value":"2026-01-01T00:00:00Z"}`, `{"value":"2026-01-01T00:00:00Z","time_zone":"Local"}`, `{"value":"2026-01-01T00:00:00Z","time_zone":"unknown/time"}`} {
		var value calendar.ZonedTime
		if err := unmarshalPayload([]byte(raw), &value); !errors.Is(err, ErrInvalidPayload) {
			t.Fatal(raw, err)
		}
	}
}

func TestRangeArguments(t *testing.T) {
	t.Parallel()
	n := int64(9007199254740993)
	zero := int64(0)
	for _, r := range []testcases.Range[int64]{{}, {Begin: &zero}, {End: &n, ExcludeEnd: true}, {Begin: &zero, End: &n}} {
		data, err := marshalPayload(r)
		check(t, err)
		var got testcases.Range[int64]
		check(t, unmarshalPayload(data, &got))
		if got.ExcludeEnd != r.ExcludeEnd || (got.Begin == nil) != (r.Begin == nil) || (got.End == nil) != (r.End == nil) || got.Begin != nil && *got.Begin != zero || got.End != nil && *got.End != n {
			t.Fatal(string(data), got)
		}
	}
	for _, raw := range []string{`null`, `{}`, `{"end":5,"exclude_end":false}`, `{"begin":1,"exclude_end":false}`, `{"begin":1,"end":2}`, `{"begin":0,"end":"2","exclude_end":true}`} {
		var got testcases.Range[int]
		if err := unmarshalPayload([]byte(raw), &got); !errors.Is(err, ErrInvalidPayload) {
			t.Fatal(raw, err)
		}
	}
	null := json.RawMessage("null")
	if _, err := marshalPayload(testcases.Range[json.RawMessage]{Begin: &null}); !errors.Is(err, ErrSerialization) {
		t.Fatal(err)
	}
}

// Use decimal text at the comparison boundary so neither implementation
// gets a chance to round the fixture through a JSON float.
type reportValues struct {
	Days  testcases.Range[pgtype.Date]
	Price string
}

func reportCases(t *testing.T) []reportValues {
	t.Helper()
	data, err := os.ReadFile("testdata/report_values.json")
	check(t, err)
	var cases []reportValues
	check(t, json.Unmarshal(data, &cases))
	if len(cases) != 6 {
		t.Fatal("report fixtures", len(cases))
	}
	return cases
}

func TestStoredValueArguments(t *testing.T) {
	t.Parallel()
	cases := reportCases(t)
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	type report struct {
		Days  testcases.Range[pgtype.Date]
		Price pgtype.Numeric
	}
	const q Queue[report] = "reports"
	values := make([]report, len(cases))
	for i, tc := range cases {
		check(t, values[i].Price.Scan(tc.Price))
		values[i].Days = tc.Days
	}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, pg.WrapTx(tx), values) }))
	for _, want := range cases {
		worked, err := pollOne(ctx, db, q.HandleTx(func(_ context.Context, _ record.Tx, _ int64, r report) error {
			raw, err := r.Price.MarshalJSON()
			check(t, err)
			if string(raw) != want.Price || !reflect.DeepEqual(r.Days, want.Days) {
				t.Fatalf("want %+v, got range %+v price %s", want, r.Days, raw)
			}
			return nil
		}))
		check(t, err)
		if !worked {
			t.Fatal("missing report", want)
		}
	}
}

func TestInvalidStoredRangeParks(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[testcases.Range[calendar.ZonedTime]] = "reports"
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload) VALUES
 ('reports','{"end":null,"exclude_end":false}'),
 ('reports','{"begin":{"value":"2025-01-01T00:00:00Z","time_zone":"Local"},"end":null,"exclude_end":true}')`)
	check(t, err)
	for range 2 {
		worked, err := pollOne(ctx, db, q.HandleTx(func(context.Context, record.Tx, int64, testcases.Range[calendar.ZonedTime]) error {
			t.Error("invalid bounds reached the handler")
			return nil
		}))
		if !worked || !errors.Is(err, ErrInvalidPayload) {
			t.Fatal(worked, err)
		}
	}
	var n int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE failed_at IS NOT NULL AND attempts=1").Scan(&n))
	if n != 2 {
		t.Fatal(n)
	}
}
