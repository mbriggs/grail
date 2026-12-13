package record_test

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"grail/arel"
	"grail/record"
)

type item struct{}

func TestChanges(t *testing.T) {
	stock := arel.Column[item, int32]("stock")
	name := arel.Column[item, string]("name")
	var changes record.Changes[item]
	record.Set(&changes, name, "tea", "tea")
	delta := record.Set(&changes, stock, 0, 3)
	if !delta.Changed() || delta.Before != 0 || delta.After != 3 || len(changes.Assignments()) != 1 || changes.Changed(name) || !changes.Changed(stock) {
		t.Fatal(delta, changes)
	}
	record.Set(&changes, stock, 0, 0)
	if len(changes.Assignments()) != 0 {
		t.Fatal("reverted field stayed dirty")
	}
}

func TestChangeComparisons(t *testing.T) {
	var c record.Changes[item]
	ts := arel.Column[item, time.Time]("stamp")
	now := time.Now()
	utc := now.UTC()
	if record.Set(&c, ts, now, utc).Changed() || record.SetNullable(&c, ts, &now, &utc).Changed() {
		t.Fatal("same instant")
	}
	if !record.SetNullable(&c, ts, &now, nil).Changed() {
		t.Fatal("missing null")
	}
	sql, args, err := arel.Update[item]("public", "items").Set(c.Assignments()...).AllRows().Build()
	if err != nil || len(args) != 1 || args[0] != nil {
		t.Fatalf("%s %v %v", sql, args, err)
	}
	record.SetNullable(&c, ts, &now, &utc)
	data := arel.Column[item, []byte]("data")
	a, b := []byte("a"), []byte("b")
	record.SetFunc(&c, data, a, b, bytes.Equal)
	if !c.Changed(data) {
		t.Fatal("bytes unchanged")
	}
	record.SetNullableFunc(&c, data, &a, &[]byte{'a'}, bytes.Equal)
	if len(c.Assignments()) != 0 {
		t.Fatal("failed to revert")
	}
}

func TestDynamicValueChanges(t *testing.T) {
	var changes record.Changes[item]
	field := arel.Column[item, any]("value")
	var a, b any = []byte("a"), []byte("b")
	if !record.Set(&changes, field, a, b).Changed() || record.Set(&changes, field, a, any([]byte("a"))).Changed() || changes.Changed(field) {
		t.Fatal(changes)
	}
	if !record.SetNullable(&changes, field, &a, &b).Changed() || !record.Set(&changes, field, a, any("a")).Changed() {
		t.Fatal(changes)
	}
}

func TestPendingDiff(t *testing.T) {
	name := arel.Column[item, string]("name")
	stock := arel.Column[item, int32]("stock")
	var patch record.Changes[item]
	old := "tea"
	record.SetNullable(&patch, name, &old, nil)
	record.Set(&patch, stock, 0, 1)
	record.Set(&patch, stock, 0, 3)
	first := patch.Diff()
	if !patch.Any() || !first.Any() || !slices.Equal(first.Names(), []string{"name", "stock"}) {
		t.Fatal(first.Names())
	}
	names := first.Names()
	names[0] = "changed"
	patch.Clear(name)
	if patch.Changed(name) || !patch.Changed(stock) || len(patch.Assignments()) != 1 {
		t.Fatal(patch)
	}
	record.Set(&patch, stock, 0, 0)
	if patch.Any() || patch.Diff().Any() {
		t.Fatal(patch)
	}
	record.Set(&patch, stock, 0, 5)
	patch.Clear()
	if patch.Any() || len(patch.Assignments()) != 0 {
		t.Fatal(patch)
	}
	if got := record.ChangeFor(first, stock); !got.Changed() || got.Before != 0 || got.After != 3 {
		t.Fatal(got)
	}
	if got := record.NullableChangeFor(first, name); !got.Changed() || got.Before == nil || *got.Before != "tea" || got.After != nil {
		t.Fatal(got)
	}
	if !first.Changed(name) || first.Names()[0] != "name" {
		t.Fatal(first.Names())
	}
}

func TestDiffColumnValues(t *testing.T) {
	var diff record.Diff[item]
	now := time.Now()
	utc := now.UTC()
	record.CompareNullable(&diff, arel.Column[item, time.Time]("at"), &now, &utc)
	data := arel.Column[item, []byte]("data")
	record.Compare(&diff, data, []byte("a"), []byte("a"))
	record.Compare(&diff, arel.Column[item, []byte]("empty"), nil, []byte{})
	value := arel.Column[item, any]("value")
	record.Compare(&diff, value, any([]byte("a")), any("a"))
	record.Compare(&diff, arel.Column[item, []int]("ids"), []int{1}, []int{1, 2})
	if !slices.Equal(diff.Names(), []string{"empty", "value", "ids"}) || record.ChangeFor(diff, data).Changed() {
		t.Fatal(diff.Names())
	}
	if got := record.ChangeFor(diff, value); !got.Changed() || got.After != "a" {
		t.Fatal(got)
	}
}

func TestPendingSliceChanges(t *testing.T) {
	var patch record.Changes[item]
	data := arel.Column[item, []byte]("data")
	if record.Set(&patch, data, []byte("a"), []byte("a")).Changed() {
		t.Fatal("equal bytes")
	}
	record.Set(&patch, data, nil, []byte{})
	if got := record.ChangeFor(patch.Diff(), data); !got.Changed() || got.Before != nil || got.After == nil {
		t.Fatal(got)
	}
	record.SetFunc(&patch, data, nil, []byte{}, bytes.Equal)
	if patch.Any() {
		t.Fatal("custom equality ignored")
	}
	ids := arel.Column[item, []int]("ids")
	record.SetNullable(&patch, ids, nil, &[]int{1, 2})
	if got := record.NullableChangeFor(patch.Diff(), ids); !got.Changed() || got.Before != nil || !slices.Equal(*got.After, []int{1, 2}) {
		t.Fatal(got)
	}
}
