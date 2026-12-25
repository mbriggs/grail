package pg_test

import (
	"math/big"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// Keep nonempty intervals separated at their endpoints. Dirty tracking
// compares proposals before PostgreSQL canonicalizes degenerate intervals.
func TestDecimalRangeChanges(t *testing.T) {
	t.Parallel()
	type interval = pgtype.Range[pgtype.Numeric]
	values := []interval{{}, {Valid: true, LowerType: pgtype.Empty, UpperType: pgtype.Empty}}
	bounds := []pgtype.BoundType{pgtype.Exclusive, pgtype.Inclusive, pgtype.Unbounded}
	for _, lower := range bounds {
		for _, upper := range bounds {
			for _, n := range []int64{1250, 1251} {
				values = append(values, interval{
					Valid: true, LowerType: lower, UpperType: upper,
					Lower: pgtype.Numeric{Valid: true, Int: big.NewInt(n), Exp: -3},
					Upper: pgtype.Numeric{Valid: true, Int: big.NewInt(n + 1000), Exp: -3},
				})
			}
			values = append(values, interval{
				Valid: true, LowerType: lower, UpperType: upper,
				Lower: pgtype.Numeric{Valid: true, Int: big.NewInt(125), Exp: -2},
				Upper: pgtype.Numeric{Valid: true, Int: big.NewInt(225), Exp: -2},
			})
		}
	}
	checkRanges(t, "numrange", values)
}

func TestIntegerRangeChanges(t *testing.T) {
	t.Parallel()
	var small []pgtype.Range[pgtype.Int4]
	var large []pgtype.Range[pgtype.Int8]
	for _, n := range []int32{-1, 0, 1} {
		x := startingAt(pgtype.Int4{Int32: n, Valid: true})
		y := startingAt(pgtype.Int8{Int64: int64(n), Valid: true})
		// pgx ignores these payloads because the upper end is unbounded.
		x.Upper, y.Upper = x.Lower, y.Lower
		small = append(small, x, startingAt(x.Lower))
		large = append(large, y, startingAt(y.Lower))
	}
	// A NULL range has neither bound, regardless of stale flags or payload.
	small = append(small, pgtype.Range[pgtype.Int4]{}, pgtype.Range[pgtype.Int4]{Lower: small[0].Lower, LowerType: pgtype.Inclusive})
	large = append(large, pgtype.Range[pgtype.Int8]{}, pgtype.Range[pgtype.Int8]{Lower: large[0].Lower, LowerType: pgtype.Inclusive})
	checkRanges(t, "int4range", small)
	checkRanges(t, "int8range", large)
}

func TestTemporalRangeChanges(t *testing.T) {
	t.Parallel()
	// A leap-day midnight crossing, a DST fold, and a microsecond change.
	east := time.FixedZone("east", 2*3600)
	at := time.Date(2024, 2, 29, 23, 30, 0, 132451000, time.UTC)
	fold := time.Date(2024, 11, 3, 1, 30, 0, 0, time.FixedZone("EDT", -4*3600))
	var dates []pgtype.Range[pgtype.Date]
	var clocks []pgtype.Range[pgtype.Timestamp]
	var instants []pgtype.Range[pgtype.Timestamptz]
	for _, v := range []time.Time{at, at.In(east), at.Add(-2 * time.Hour).In(east), at.Add(time.Microsecond),
		fold, fold.Add(time.Hour).In(time.FixedZone("EST", -5*3600))} {
		for _, modifier := range []pgtype.InfinityModifier{pgtype.Finite, pgtype.NegativeInfinity, pgtype.Infinity} {
			d := pgtype.Date{Time: v, Valid: true, InfinityModifier: modifier}
			dates = append(dates, startingAt(d))
			clocks = append(clocks, startingAt(pgtype.Timestamp(d)))
			instants = append(instants, startingAt(pgtype.Timestamptz(d)))
		}
	}
	t.Run("date", func(t *testing.T) { checkRanges(t, "daterange", dates) })
	t.Run("timestamp", func(t *testing.T) { checkRanges(t, "tsrange", clocks) })
	t.Run("instant", func(t *testing.T) { checkRanges(t, "tstzrange", instants) })
}

func startingAt[T any](v T) pgtype.Range[T] {
	return pgtype.Range[T]{Valid: true, Lower: v, LowerType: pgtype.Inclusive, UpperType: pgtype.Unbounded}
}

func checkRanges[T any](t *testing.T, typ string, values []pgtype.Range[T]) {
	t.Helper()
	db := testdb.Postgres(t)
	type rate struct{}
	field := arel.Column[*rate, pgtype.Range[T]]("band")
	rows, err := pgdb.Wrap(db).Query(t.Context(), `
		WITH samples AS (SELECT * FROM unnest($1::`+typ+`[]) WITH ORDINALITY AS x(v,i))
		SELECT a.i-1, b.i-1, a.v IS DISTINCT FROM b.v
		FROM samples a CROSS JOIN samples b`, values)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	count := 0
	for rows.Next() {
		var i, j int
		var changed bool
		if err := rows.Scan(&i, &j, &changed); err != nil {
			t.Fatal(err)
		}
		var diff record.Diff[rate]
		record.Compare(&diff, field, values[i], values[j], pgdb.Equal)
		if diff.Any() != changed {
			t.Fatalf("%v vs %v: PostgreSQL changed %t", values[i], values[j], changed)
		}
		count++
	}
	if rows.Err() != nil || count != len(values)*len(values) {
		t.Fatal(count, rows.Err())
	}
}

func TestDecimalMultirangeChanges(t *testing.T) {
	t.Parallel()
	db, err := testdb.Postgres(t).Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Release()
	types, err := db.Conn().LoadTypes(t.Context(), []string{"pg_catalog._nummultirange"})
	if err != nil {
		t.Fatal(err)
	}
	db.Conn().TypeMap().RegisterTypes(types)
	type interval = pgtype.Range[pgtype.Numeric]
	type tiers = pgtype.Multirange[interval]
	type rate struct{}
	field := arel.Column[*rate, []tiers]("bands")
	var original []tiers
	if err := db.QueryRow(t.Context(), `SELECT ARRAY['{(,1.250],[2,3)}'::nummultirange, '{}', NULL]`).Scan(&original); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{
		`{"{(,1.25],[2.00,3.0)}","{}",NULL}`,
		`{"{(,1.25],[2.00,3.0)}",NULL,"{}"}`,
		`{"{(,1.25],[2.00,3.1)}","{}",NULL}`,
		`{"{(,1.25]}","{}",NULL}`,
		`{}`,
	} {
		var proposed []tiers
		var changed bool
		if err := db.QueryRow(t.Context(), `SELECT $1::text::nummultirange[], $1::text::nummultirange[] IS DISTINCT FROM $2::nummultirange[]`, input, original).Scan(&proposed, &changed); err != nil {
			t.Fatal(err)
		}
		var diff record.Diff[rate]
		record.Compare(&diff, field, original, proposed, pgdb.Equal)
		if diff.Any() != changed {
			t.Fatalf("%s: PostgreSQL changed %t", input, changed)
		}
	}
}
