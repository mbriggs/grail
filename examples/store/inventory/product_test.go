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
