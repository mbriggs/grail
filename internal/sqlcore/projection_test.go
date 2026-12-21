package sqlcore_test

import (
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

func TestEmptyProjection(t *testing.T) {
	type item struct{ ID int }
	id := arel.Column[item, int]("id")
	q := arel.From[item]("", "items")
	field := arel.Into(id, func(row *item) *int { return &row.ID })
	rows := arel.SelectInto(q.Limit(0), field)
	for _, s := range []arel.Selection[item]{rows, &rows} {
		got, known, err := sqlcore.KnownRows(s)
		if err != nil || !known || got == nil || len(got) != 0 {
			t.Fatalf("empty rows: %v %t %v", got, known, err)
		}
	}
	count := arel.CountOf(q.None(), id)
	for _, s := range []arel.Selection[int64]{count, &count} {
		got, known, err := sqlcore.KnownRows(s)
		if err != nil || !known || !slices.Equal(got, []int64{0}) {
			t.Fatalf("empty count: %v %t %v", got, known, err)
		}
	}
	if _, known, err := sqlcore.KnownRows(arel.SelectInto(q, field)); known || err != nil {
		t.Fatalf("unbounded selection: %t %v", known, err)
	}
}
