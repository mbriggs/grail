package inventory

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

// PlacementFor opens a warehouse slot for editing. Only an unassigned
// product starts at the suggested aisle. The caller decides whether to save.
func (w Warehouse) PlacementFor(ctx context.Context, db sqlite.DB, productID int64, suggested string) (Placement, error) {
	found, err := Warehouses.Placements.For(&w).Where(Placements.ProductID.Eq(productID)).Take(ctx, db)
	if err == nil {
		return *found, nil
	}
	if !report.IsOnly(err, sql.ErrNoRows) {
		return Placement{}, err
	}
	row := Placements.New()
	row.Region, row.WarehouseCode = w.Region, w.Code
	row.ProductID, row.Aisle = productID, suggested
	return row, nil
}
