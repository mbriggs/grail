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
	var slots []WarehouseSlot
	rows, err := db.QueryContext(ctx, `SELECT w.region,w.code,l.id IS NOT NULL,coalesce(l.id,0),coalesce(l.aisle,'')
 FROM warehouses w LEFT JOIN placements l ON w.region=l.region AND w.code=l.warehouse_code AND l.product_id=?
 ORDER BY w.region,w.code`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var row WarehouseSlot
		if err := rows.Scan(&row.Region, &row.Code, &row.Existing, &row.ID, &row.Aisle); err != nil {
			return nil, err
		}
		slots = append(slots, row)
	}
	return slots, rows.Err()
}
