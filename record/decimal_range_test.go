package record_test

import (
	"math/big"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"grail/arel"
	"grail/internal/testdb"
	"grail/record"
)

// Keep nonempty intervals separated at their endpoints. Dirty tracking
// compares proposals before PostgreSQL canonicalizes degenerate intervals.
func TestDecimalRangeChanges(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t)
	type interval = pgtype.Range[pgtype.Numeric]
	type rate struct{}
	field := arel.Column[rate, interval]("band")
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
	rows, err := db.Query(t.Context(), `
		WITH samples AS (SELECT * FROM unnest($1::numrange[]) WITH ORDINALITY AS x(v,i))
		SELECT a.i-1, b.i-1, a.v IS DISTINCT FROM b.v
		FROM samples a CROSS JOIN samples b`, values)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var i, j int
		var changed bool
		if err := rows.Scan(&i, &j, &changed); err != nil {
			t.Fatal(err)
		}
		var diff record.Diff[rate]
		record.Compare(&diff, field, values[i], values[j])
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
	field := arel.Column[rate, []tiers]("bands")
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
		record.Compare(&diff, field, original, proposed)
		if diff.Any() != changed {
			t.Fatalf("%s: PostgreSQL changed %t", input, changed)
		}
	}
}
