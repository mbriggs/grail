package arel_test

import (
	"database/sql"
	"testing"

	"github.com/mbriggs/grail/arel"
	_ "modernc.org/sqlite"
)

func TestNoneAggregateHasNoRows(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	q := arel.From[item]("", "items").Project(arel.Count[item]())
	for _, none := range []bool{false, true} {
		src := q
		if none {
			src = q.None()
		}
		query, args, err := src.BuildExistsFor(arel.SQLite)
		if err != nil {
			t.Fatal(err)
		}
		var exists bool
		if err := db.QueryRowContext(t.Context(), query, args...).Scan(&exists); err != nil || exists == none {
			t.Fatal(query, exists, err)
		}
	}
}

func TestRecursiveSQLiteRejectsStepPagination(t *testing.T) {
	q := arel.From[item]("", "items")
	cte := arel.Recursive("walk", q, q.Limit(1))
	if sql, _, err := q.WithRecursive(cte).BuildFor(arel.SQLite); err == nil {
		t.Fatal(sql)
	}
}
