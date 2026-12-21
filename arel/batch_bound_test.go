package arel_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	appdb "github.com/mbriggs/grail/testdb"
)

// Each row is a three-bit number. Reversing an order component flips
// its bit in the row's rank. Compare the complete set on each side of
// every pivot without reconstructing the SQL predicate in Go.
func TestBatchBounds(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		checkBatchBounds(t, db, arel.SQLite)
	})
	t.Run("Postgres", func(t *testing.T) {
		db := stdlib.OpenDBFromPool(testdb.Postgres(t))
		defer testcases.Close(t, db)
		checkBatchBounds(t, db, arel.PostgreSQL)
	})
}

func checkBatchBounds(t *testing.T, db *sql.DB, d arel.Dialect) {
	ctx := t.Context()
	_, err := db.ExecContext(ctx, "CREATE TABLE bits(a int,b int,c int,PRIMARY KEY(a,b,c))")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, "INSERT INTO bits VALUES (0,0,0),(0,0,1),(0,1,0),(0,1,1),(1,0,0),(1,0,1),(1,1,0),(1,1,1)")
	if err != nil {
		t.Fatal(err)
	}
	base := arel.From[item]("", "bits").As("k")
	for mask := 0; mask < 8; mask++ {
		q := base
		for i, col := range []arel.Column[item, int]{"a", "b", "c"} {
			order := col.Asc()
			if mask&(4>>i) != 0 {
				order = col.Desc()
			}
			q = q.Order(order)
		}
		for pivot := 0; pivot < 8; pivot++ {
			values := []any{pivot >> 2, pivot >> 1 & 1, pivot & 1}
			for _, before := range []bool{false, true} {
				for _, inclusive := range []bool{false, true} {
					query, args, err := base.Where(sqlcore.BatchBound(q, values, before, inclusive)).BuildFor(d)
					if err != nil || len(args) != 3 || strings.Contains(query, " OR ") != (mask != 0 && mask != 7) {
						t.Fatal(query, args, err)
					}
					var got, want int
					err = db.QueryRowContext(ctx, "SELECT coalesce(sum(1 << (4*a+2*b+c)),0) FROM ("+query+") AS page", args...).Scan(&got)
					for rank := 0; rank < 8; rank++ {
						target := pivot ^ mask
						if rank == target && inclusive || before && rank < target || !before && rank > target {
							want |= 1 << (rank ^ mask)
						}
					}
					if err != nil || got != want {
						t.Fatalf("mask %03b pivot %03b: got %08b want %08b for %s: %v", mask, pivot, got, want, query, err)
					}
				}
			}
		}
	}
}

func TestInvalidBatchBounds(t *testing.T) {
	q := arel.From[item]("", "bits")
	for _, ordered := range []arel.Select[item]{q, q.Order(id.Asc(), id.Desc()), q.Order(arel.Order[item]{})} {
		if _, _, err := q.Where(sqlcore.BatchBound(ordered, []any{1}, false, false)).Build(); err == nil {
			t.Fatal("accepted incomplete order")
		}
	}
}

func TestSQLiteCollatedBatchSeek(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, "CREATE TABLE warehouses(region TEXT, code TEXT, PRIMARY KEY(region COLLATE NOCASE,code)) WITHOUT ROWID")
	if err != nil {
		t.Fatal(err)
	}
	region := sqlcore.SQLiteCollate(arel.Column[item, any]("region").Expr(), "NOCASE")
	code := sqlcore.SQLiteCollate(arel.Column[item, any]("code").Expr(), "BINARY")
	q := arel.From[item]("", "warehouses").Order(region.Asc(), code.Asc())
	query, args, err := q.Where(sqlcore.BatchBound(q, []any{"ca", "B"}, false, false)).Limit(10).BuildFor(arel.SQLite)
	if err != nil || len(args) != 3 {
		t.Fatal(query, args, err)
	}
	plan := appdb.SQLitePlan(t, db, query, args...)
	first, _, _ := strings.Cut(plan, "\n")
	if !strings.Contains(first, "SEARCH warehouses") {
		t.Fatal(plan, query)
	}
}
