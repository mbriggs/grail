package arel_test

import (
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

func TestGroupedWritesRecheckLocalSpecialPredicates(t *testing.T) {
	q := arel.From[item]("public", "items")
	for name, pred := range map[string]arel.Predicate[item]{
		"array":        (arel.Array[item, string]{Column: arel.Column[item, []string]("tags")}).Contains("x"),
		"text":         title.Search("english", "x"),
		"vector":       (arel.TSVector[item, string]{Column: arel.Column[item, string]("search")}).Search("english", "x"),
		"plain vector": (arel.TSVector[item, string]{Column: arel.Column[item, string]("search")}).PlainSearch("english", "x"),
		"tuples":       sqlcore.InTuples([]arel.Expr[item, any]{arel.Column[item, any]("id").Expr()}, [][]any{{1}}),
	} {
		t.Run(name, func(t *testing.T) {
			scope, err := sqlcore.GroupedWriteScope(q.Where(pred).GroupBy(id), []string{"id"}, nil)
			must(t, err)
			mutation, err := sqlcore.FilteredUpdate(scope, score.Set(2))
			must(t, err)
			sql, _, err := mutation.Build()
			must(t, err)
			// A repeated predicate outside the key subquery protects against concurrent changes.
			if strings.Count(sql, "WHERE") != 2 {
				t.Fatal(sql)
			}
		})
	}
}

func TestExcludedSQLiteDateComparisonUsesCalendarDay(t *testing.T) {
	day := sqlcore.SQLiteDateColumn[item]("day")
	at := time.Date(2026, 12, 19, 13, 4, 0, 0, time.UTC)
	sql, args, err := arel.Update[item]("", "items").Set(score.Set(1)).Where(day.Excluded().Eq(at)).BuildFor(arel.SQLite)
	must(t, err)
	if len(args) != 2 || args[1] != "2026-12-19" {
		t.Fatal(sql, args)
	}
}
