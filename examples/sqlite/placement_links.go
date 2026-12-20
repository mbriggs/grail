package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
)

// PlacementIDs are independent selections. A picker may combine any
// warehouse and product the operator can access.
type PlacementIDs struct {
	Warehouse string
	Product   string
}

// PlacementLinks signs and resolves the two selectors in the aisle editor.
type PlacementLinks struct {
	warehouses *signed.Verifier[[]string]
	products   *signed.Verifier[int64]
}

// NewPlacementLinks uses the Rails model names and signed_id purpose :placement.
func NewPlacementLinks(secrets ...[]byte) (PlacementLinks, error) {
	w, err := signed.New[[]string]("warehouse/placement", secrets...)
	if err != nil {
		return PlacementLinks{}, err
	}
	p, err := signed.New[int64]("product/placement", secrets...)
	return PlacementLinks{w, p}, err
}

// Sign uses the loaded keys even if a form has edited the public fields.
// This catalog uses nonempty warehouse keys and positive product IDs.
func (links PlacementLinks) Sign(warehouse inventory.Warehouse, product inventory.Product, until time.Time) (PlacementIDs, error) {
	w, ok := inventory.Warehouses.Original(warehouse)
	p, loaded := inventory.Products.Original(product)
	if !ok || !loaded || w.Region == "" || w.Code == "" || p.ID <= 0 {
		return PlacementIDs{}, signed.ErrInvalid
	}
	wh, err := links.warehouses.SignURL([]string{w.Region, w.Code}, until)
	if err != nil {
		return PlacementIDs{}, err
	}
	id, err := links.products.SignURL(p.ID, until)
	if err != nil {
		return PlacementIDs{}, err
	}
	return PlacementIDs{wh, id}, nil
}

// Open checks the operator's current scopes before opening the slot.
// The boolean asks the caller to refresh links signed by a previous key.
// Use a transaction for a consistent view and repeat authorization on save.
func (links PlacementLinks) Open(ctx context.Context, db sqlite.DB, ids PlacementIDs, warehouses sqlite.Relation[inventory.Warehouse], products sqlite.Relation[inventory.Product]) (inventory.Placement, bool, error) {
	key, oldWarehouse, err := links.warehouses.VerifyWithRotation(ids.Warehouse)
	// Decoding directly into [2]string would discard extra components.
	if err != nil || len(key) != 2 || key[0] == "" || key[1] == "" {
		return inventory.Placement{}, false, signed.ErrInvalid
	}
	id, oldProduct, err := links.products.VerifyWithRotation(ids.Product)
	if err != nil || id <= 0 {
		return inventory.Placement{}, false, signed.ErrInvalid
	}
	warehouse := inventory.Warehouse{Region: key[0], Code: key[1]}
	if ok, containsErr := warehouses.Contains(ctx, db, warehouse); containsErr != nil {
		return inventory.Placement{}, false, containsErr
	} else if !ok {
		return inventory.Placement{}, false, sql.ErrNoRows
	}
	if ok, containsErr := products.Contains(ctx, db, inventory.Product{ID: id}); containsErr != nil {
		return inventory.Placement{}, false, containsErr
	} else if !ok {
		return inventory.Placement{}, false, sql.ErrNoRows
	}
	row, err := warehouse.PlacementFor(ctx, db, id, "")
	return row, err == nil && (oldWarehouse || oldProduct), err
}
