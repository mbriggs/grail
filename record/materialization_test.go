package record_test

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

type decline struct{ From, To int32 }

// Compare each known change with smaller changes for the same SKU on later days.
func declines(cte arel.CTE) arel.RowProjection[decline] {
	known := arel.From[reading]("", "known")
	to := arel.Ref[reading]("later", readingID)
	join := arel.On(sku, known.As("later"), sku).And(
		day.Expr().LtExpr(arel.Ref[reading]("later", day)),
		units.Expr().GtExpr(arel.Ref[reading]("later", units)))
	return arel.SelectInto(known.With(cte).Join(join).Order(readingID.Asc(), to.Asc()),
		arel.Into(readingID, func(r *decline) *int32 { return &r.From }),
		arel.Into(to, func(r *decline) *int32 { return &r.To }))
}

const (
	defaultPlan = iota
	materialize
	allowInlining
)

func reportSources() []arel.CTE {
	base := arel.Named("known", observations.Where(day.Expr().Gte(2), units.IsNotNull()))
	return []arel.CTE{defaultPlan: base, materialize: base.Materialized(), allowInlining: base.NotMaterialized()}
}

func TestRailsMaterialization(t *testing.T) {
	db, out := railsComparison(t, `
db = ActiveRecord::Base.connection
db.execute("`+stockSetup+`")
r = Arel::Table.new(name: :readings)
source = r.project(Arel.star).where(r[:day].gteq(2)).where(r[:units].not_eq(nil))
rows = [nil, true, false].map do |hint|
  cte = Arel::Nodes::Cte.new("known", source, materialized: hint)
  a = cte.to_table
  b = a.alias("later")
  query = a.project(a[:id], b[:id]).with(cte).join(b).on(
    a[:sku].eq(b[:sku]).and(a[:day].lt(b[:day])).and(a[:units].gt(b[:units])))
  db.select_rows(query.order(a[:id], b[:id]).to_sql).map { |x, y| {From: x, To: y} }
end
puts JSON.generate(rows)
`)
	var want [][]decline
	if err := json.Unmarshal(out, &want); err != nil || len(want) != 3 {
		t.Fatal(err, string(out))
	}
	ctx := t.Context()
	if _, err := db.Exec(ctx, stockSetup); err != nil {
		t.Fatal(err)
	}
	for i, src := range reportSources() {
		got, err := record.Pluck(ctx, db, declines(src))
		if err != nil || len(got) == 0 || !reflect.DeepEqual(got, want[i]) {
			t.Fatal(i, got, err, string(out))
		}
	}
}

func TestMaterialization(t *testing.T) {
	ctx := t.Context()
	want := []decline{{4, 5}, {4, 6}}
	t.Run("postgres", func(t *testing.T) {
		db, err := testdb.Postgres(t).Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Release()
		if _, err := db.Exec(ctx, stockSetup); err != nil {
			t.Fatal(err)
		}
		for i, src := range reportSources() {
			q := declines(src)
			got, err := record.Pluck(ctx, db, q)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatal(i, got, err)
			}
			stmt, args, err := q.Build()
			if err != nil {
				t.Fatal(err)
			}
			var plan json.RawMessage
			if err := db.QueryRow(ctx, "EXPLAIN (FORMAT JSON) "+stmt, args...).Scan(&plan); err != nil {
				t.Fatal(err)
			}
			scans := strings.Count(string(plan), `"CTE Scan"`)
			t.Logf("mode %d, CTE scans %d", i, scans)
			if i == materialize && scans != 2 || i == allowInlining && scans != 0 {
				t.Fatal(string(plan))
			}
		}
	})
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(ctx, stockSetup); err != nil {
			t.Fatal(err)
		}
		for i, src := range reportSources() {
			q := declines(src)
			got, err := sqlite.Pluck(ctx, db, q)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatal(i, got, err)
			}
			stmt, args, err := q.BuildFor(arel.SQLite)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+stmt, args...)
			if err != nil {
				t.Fatal(err)
			}
			var materialized bool
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				materialized = materialized || strings.Contains(detail, "MATERIALIZE known")
			}
			t.Logf("mode %d, materialized %v", i, materialized)
			if err := rows.Err(); err != nil || i == materialize && !materialized {
				t.Fatal(stmt, err)
			}
		}
	})
}
