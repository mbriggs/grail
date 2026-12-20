package inventory

import (
	"testing"
)

func TestStockBounds(t *testing.T) {
	for _, n := range []int64{-1, 0, 2147483647, 2147483648} {
		errs := ProductInput{Name: "Item", InventoryCount: n}.Validate()
		if (errs.Err() == nil) != (n >= 0 && n <= 2147483647) {
			t.Fatal(n, errs)
		}
	}
}
