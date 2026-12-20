package recordgen

import (
	"fmt"
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/schema"
)

// PostgreSQL receives the original binary values, then renders the text
// that inspection sees and applies each typmod independently of Grail.
func TestIntervalModifiers(t *testing.T) {
	ctx := t.Context()
	tx, err := testdb.Postgres(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.Rollback(t, tx)
	if _, err = tx.Exec(ctx, "SET LOCAL IntervalStyle = postgres"); err != nil {
		t.Fatal(err)
	}
	inputs := []pgtype.Interval{{Valid: true}}
	for _, sign := range []int32{-1, 1} {
		for _, us := range []int64{1, 5, 50, 500, 5000, 50000, 500000, 3599999999, 86400000000, 3600000000000500000} {
			inputs = append(inputs, pgtype.Interval{Valid: true, Months: sign * 15, Days: -sign * 31, Microseconds: int64(sign) * us})
		}
	}
	declarations := []string{"interval year", "interval month", "interval year to month", "interval day", "interval hour", "interval day to hour", "interval minute", "interval hour to minute", "interval day to minute"}
	for _, decl := range []string{"interval", "interval second", "interval day to second", "interval hour to second", "interval minute to second"} {
		declarations = append(declarations, decl)
		for precision := 0; precision <= 6; precision++ {
			declarations = append(declarations, fmt.Sprintf("%s(%d)", decl, precision))
		}
	}
	for _, decl := range declarations {
		var text []string
		var stored []pgtype.Interval
		err = tx.QueryRow(ctx, "SELECT array_agg(v::text),array_agg(v::"+decl+") FROM unnest($1::interval[]) AS v", inputs).Scan(&text, &stored)
		if err != nil || len(text) != len(inputs) || len(stored) != len(inputs) {
			t.Fatal(decl, err)
		}
		for i, value := range text {
			c := schema.Column{TypeSchema: "pg_catalog", Type: "interval", SQLType: decl, Default: "'" + value + "'::interval"}
			got, ok := literalDefault(c, scalar(c))
			if !ok || got != fmt.Sprintf("%#v", stored[i]) {
				t.Fatalf("%s %s got %q want %#v", decl, value, got, stored[i])
			}
		}
	}
}

func TestIntervalDefaults(t *testing.T) {
	for _, sql := range []string{"'infinity'::interval", "'1 day'::text", "'1 day'::interval(7)", "make_interval(days => 1)", "'P1D'::interval", "'1 day'::interval + '1 hour'::interval"} {
		c := schema.Column{TypeSchema: "pg_catalog", Type: "interval", SQLType: "interval", Default: sql}
		if got, ok := literalDefault(c, scalar(c)); ok {
			t.Errorf("%s generated %q", sql, got)
		}
	}
	for _, n := range []int64{math.MinInt64, math.MaxInt64} {
		if _, ok := roundMicros(n, 10); ok {
			t.Errorf("rounded %d beyond int64", n)
		}
		if got, ok := roundMicros(n, 1); !ok || got != n {
			t.Fatal(got, ok)
		}
	}
}
