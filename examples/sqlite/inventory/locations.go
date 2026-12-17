package inventory

import (
	"context"
	"github.com/mbriggs/grail/record/sqlite"
)

type WarehouseSlot struct {
	Region, Code, Aisle string
	Existing            bool
	ID                  int64
}

// Warehouse region has SQLite NOCASE collation. Let the parent column
// match imported placements even when the stored spelling differs.
func WarehouseSlots(ctx context.Context, db sqlite.DB, id int64) ([]WarehouseSlot, error) {
	return sqlite.Collect(ctx, db, `SELECT w.region,w.code,l.id IS NOT NULL,coalesce(l.id,0),coalesce(l.aisle,'')
 FROM warehouses w LEFT JOIN placements l ON w.region=l.region AND w.code=l.warehouse_code AND l.product_id=?
 ORDER BY w.region,w.code`, []any{id}, func(row sqlite.Row) (WarehouseSlot, error) {
		var slot WarehouseSlot
		err := row.Scan(&slot.Region, &slot.Code, &slot.Existing, &slot.ID, &slot.Aisle)
		return slot, err
	})
}
