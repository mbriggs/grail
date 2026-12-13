package record_test

import (
	"slices"
	"testing"
	"time"

	"grail/arel"
	"grail/record"
)

type item struct{}

func TestDiffColumnValues(t *testing.T) {
	var diff record.Diff[item]
	now := time.Now()
	utc := now.UTC()
	record.CompareNullable(&diff, arel.Column[item, time.Time]("at"), &now, &utc)
	data := arel.Column[item, []byte]("data")
	record.Compare(&diff, data, []byte("a"), []byte("a"))
	record.Compare(&diff, arel.Column[item, []byte]("empty"), nil, []byte{})
	value := arel.Column[item, any]("value")
	record.Compare(&diff, value, any([]byte("a")), any([]byte("a")))
	if diff.Changed(value) {
		t.Fatal("dynamic blobs differ")
	}
	record.Compare(&diff, value, any([]byte("a")), any("a"))
	record.Compare(&diff, arel.Column[item, []int]("ids"), []int{1}, []int{1, 2})
	if !slices.Equal(diff.Names(), []string{"empty", "value", "ids"}) || record.ChangeFor(diff, data).Changed() {
		t.Fatal(diff.Names())
	}
	if got := record.ChangeFor(diff, value); !got.Changed() || got.After != "a" {
		t.Fatal(got)
	}
}

func TestCompareNullable(t *testing.T) {
	col := arel.Column[item, int]("count")
	for _, tc := range []struct {
		before, after *int
		changed       bool
	}{{nil, nil, false}, {nil, new(int), true}, {new(int), nil, true}, {new(int), new(int), false}} {
		var d record.Diff[item]
		record.CompareNullable(&d, col, tc.before, tc.after)
		got := record.NullableChangeFor(d, col)
		if got.Changed() != tc.changed || d.Any() != tc.changed || tc.changed && (got.Before != tc.before || got.After != tc.after) {
			t.Fatal(tc, got)
		}
	}
}
