package inventory

import (
	"errors"
	"testing"

	"grail/model"
)

func TestSaveRejectsInvalidInputBeforeSQL(t *testing.T) {
	for _, id := range []int64{0, 7} {
		_, err := (ProductInput{Name: " \t ", InventoryCount: -1}).Save(t.Context(), nil, id)
		var fields model.Errors[Product]
		if !errors.As(err, &fields) || fields.Message(Products.Name) == "" || fields.Message(Products.InventoryCount) == "" {
			t.Fatalf("missing validation for id %d: %v", id, err)
		}
	}
}

func BenchmarkProductAssignments(b *testing.B) {
	old := Product{ID: 7, Name: "Tea", InventoryCount: 2}
	input := ProductInput{Name: " Coffee ", InventoryCount: 0}
	for b.Loop() {
		fields := input.fields(&old)
		if len(fields) != 2 || fields[0].Value() != "Coffee" || fields[1].Value() != int32(0) {
			b.Fatal(fields)
		}
	}
}
