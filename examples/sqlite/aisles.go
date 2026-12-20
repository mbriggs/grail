package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	record "github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/sqlite"
)

// AssignAisles imports a warehouse's product-to-aisle assignments atomically.
// Products missing from the import retain their placements.
func AssignAisles(ctx context.Context, db *sql.DB, warehouse inventory.Warehouse, aisles map[int64]string) error {
	if len(aisles) == 0 {
		return nil
	}
	ids := slices.Sorted(maps.Keys(aisles))
	for _, id := range ids {
		if strings.TrimSpace(aisles[id]) == "" {
			return fmt.Errorf("product %d has a blank aisle", id)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p := inventory.Placements
	opts := record.UpsertOptions[inventory.Placement]{
		CreateFrom:  inventory.Warehouses.Placements.For(&warehouse),
		UniqueIndex: "product_at_warehouse",
		UpdateOnly:  record.Targets[inventory.Placement]{p.Aisle},
	}
	// Two shared warehouse parameters and two per placement.
	for batch := range slices.Chunk(ids, (900-2)/2) {
		rows := make([]record.Row[inventory.Placement], len(batch))
		for i, id := range batch {
			rows[i] = record.Row[inventory.Placement]{p.ProductID.Set(id), p.Aisle.Set(strings.TrimSpace(aisles[id]))}
		}
		stmt, err := inventory.Placements.BuildUpsert(rows, opts)
		if err != nil {
			return err
		}
		written, err := sqlite.Exec(ctx, tx, stmt)
		if err != nil {
			return err
		}
		// A trigger can skip a row without failing the statement.
		if written != int64(len(batch)) {
			return fmt.Errorf("assigned %d of %d aisles in batch", written, len(batch))
		}
	}
	return tx.Commit()
}
