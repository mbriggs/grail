package arel_test

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
)

func TestNoneAggregateHasNoRows(t *testing.T) {
	q := arel.From[item]("public", "items").Project(arel.Count[item]()).None()
	for _, dialect := range []arel.Dialect{arel.SQLite, arel.PostgreSQL} {
		sql, _, err := q.BuildFor(dialect)
		if err != nil || !strings.Contains(sql, "LIMIT 0") {
			t.Fatal(sql, err)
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
