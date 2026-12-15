package record_test

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

func TestCounterValidation(t *testing.T) {
	s := record.NewStore[book]("public", "books", []string{"id"}, []string{"id", "reads", "updated_at"}, nil).WithLockVersion()
	num := arel.NumericColumn[*book, int64, int64, int64]
	id, reads := num("id"), num("reads")
	stamp := arel.Column[*book, time.Time]("updated_at")
	add := record.Add(reads, 1)
	for i, changes := range [][]record.CounterUpdate[book]{nil, {{}}, {record.Touch(stamp)}, {add, add}, {record.Add(id, 1)}, {record.Add(num("lock_version"), 2)}, {record.Add(num("missing"), 1)}, {add, record.Touch(stamp), record.TouchAt(stamp, time.Now())}} {
		if _, err := s.UpdateCounters(t.Context(), nil, []any{1}, changes...); err == nil {
			t.Fatal(i)
		}
	}
	if _, err := s.UpdateCounters(t.Context(), nil, nil, add); err == nil {
		t.Fatal("missing key")
	}
	table := s.Table()
	filtered := table.Where(id.Eq(1))
	for i, scope := range []arel.Source[*book]{nil, table, filtered.Order(id.Asc()), filtered.Limit(1), filtered.As("alias"), arel.From[*book]("other", "books").Where(id.Eq(1)), arel.From[*book]("public", "other").Where(id.Eq(1))} {
		if _, err := s.UpdateCountersWhere(t.Context(), nil, scope, add); err == nil {
			t.Fatal(i)
		}
	}
}
