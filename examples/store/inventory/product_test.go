package inventory

import (
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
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

func BenchmarkProductDiff(b *testing.B) {
	now := time.Now()
	before := Product{ID: 1234, Name: "Tea", InventoryCount: 700, CreatedAt: now, UpdatedAt: now, LockVersion: 456}
	for _, name := range []string{"unchanged", "restock"} {
		b.Run(name, func(b *testing.B) {
			after := before
			after.CreatedAt = now.UTC()
			if name == "restock" {
				after.InventoryCount++
				after.UpdatedAt = now.Add(time.Second)
				after.LockVersion++
			}
			b.ReportAllocs()
			for b.Loop() {
				d := Products.Diff(&before, &after)
				if d.Any() != (name == "restock") {
					b.Fatal(d.Names())
				}
			}
		})
	}
}

func BenchmarkProductAssignments(b *testing.B) {
	old := Product{ID: 7, Name: "Tea", InventoryCount: 2}
	input := ProductInput{Name: " Coffee ", InventoryCount: 0}
	b.ReportAllocs()
	for b.Loop() {
		next := input.apply(old)
		var fields record.Row[Product]
		record.AppendChange(&fields, &Products.Name, old.Name, next.Name, false)
		record.AppendChange(&fields, &Products.InventoryCount, old.InventoryCount, next.InventoryCount, false)
		if len(fields) != 2 || fields[0].Value() != "Coffee" || fields[1].Value() != int32(0) {
			b.Fatal(fields)
		}
	}
}

// Keep query construction separate from the cost of executing SQL.
func BenchmarkSubscriberScope(b *testing.B) {
	owner := Product{ID: 1}
	edge := Products.Subscribers
	b.Run("relation", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = edge.Association.For(&owner).Query()
		}
	})
	b.Run("direct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = edge.For(&owner).Query()
		}
	})
}
