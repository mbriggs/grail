package inventory

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

func (p Product) InStock() bool { return p.InventoryCount > 0 }

type ProductInput struct {
	Name           string `form:"name" label:"Product name"`
	InventoryCount int32  `form:"inventory_count" label:"Inventory count"`
}

var ErrStale = record.ErrStale

func (p ProductInput) Validate() model.Errors[Product] {
	var errs model.Errors[Product]
	validateName(&errs, p.Name)
	validateStock(&errs, p.InventoryCount)
	return errs
}

func validateName(errs *model.Errors[Product], name string) {
	errs.Require(Products.Name, name, "Enter a product name.")
	if !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		errs.Add(Products.Name, "Enter a valid product name.")
	}
}

func validateStock(errs *model.Errors[Product], count int32) {
	if count < 0 {
		errs.Add(Products.InventoryCount, "Stock cannot be negative.")
	}
}

func (p ProductInput) apply(row Product) Product {
	row.Name = strings.TrimSpace(p.Name)
	row.InventoryCount = p.InventoryCount
	return row
}

func (p ProductInput) Save(ctx context.Context, db record.DB, id int64) (Product, error) {
	return p.save(ctx, db, id, nil)
}

// SaveIfCurrent compares the submitted version including the initial zero.
func (p ProductInput) SaveIfCurrent(ctx context.Context, db record.DB, id int64, version int64) (Product, error) {
	return p.save(ctx, db, id, &version)
}

func (p ProductInput) save(ctx context.Context, db record.DB, id int64, version *int64) (Product, error) {
	if err := p.Validate().Err(); err != nil {
		return Product{}, err
	}
	if id == 0 {
		return Products.Save(ctx, db, p.apply(Products.New()))
	}
	return saveProductEdit(ctx, db, id, version, func(row Product) (Product, error) {
		return p.apply(row), nil
	})
}

// PatchProduct applies a parsed edit to the current version under lock.
// The edit must do no I/O. Only changed product fields can reach Save.
func PatchProduct(ctx context.Context, db record.DB, id, version int64, edit func(Product) (Product, error)) (Product, error) {
	return saveProductEdit(ctx, db, id, &version, func(row Product) (Product, error) {
		next, err := edit(row)
		if err != nil {
			return Product{}, err
		}
		var issues model.Errors[Product]
		if next.Name != row.Name {
			validateName(&issues, next.Name)
			row.Name = strings.TrimSpace(next.Name)
		}
		validateStock(&issues, next.InventoryCount)
		row.InventoryCount = next.InventoryCount
		return row, issues.Err()
	})
}

// Apply permitted input to the locked row. Derive notifications from the
// returned row so a database trigger can still change the outcome.
func saveProductEdit(ctx context.Context, db record.DB, id int64, version *int64, propose func(Product) (Product, error)) (Product, error) {
	return record.Transaction(ctx, db, func(tx pgx.Tx) (Product, error) {
		old, err := Products.Where(Products.ID.Eq(id)).ForUpdate().First(ctx, tx)
		if err != nil {
			return Product{}, err
		}
		if version != nil && *version != old.LockVersion {
			return Product{}, ErrStale
		}
		proposal, err := propose(*old)
		if err != nil {
			return Product{}, err
		}
		if proposal.Name == old.Name && proposal.InventoryCount == old.InventoryCount {
			return *old, nil
		}
		saved, err := Products.Save(ctx, tx, proposal)
		if err != nil {
			return Product{}, err
		}
		if old.InventoryCount == 0 && saved.InStock() {
			return saved, saved.enqueueRestocks(ctx, tx)
		}
		return saved, nil
	})
}

// ReserveStock decrements only when the current inventory can fill the request.
// A missing product and insufficient stock both return false.
func ReserveStock(ctx context.Context, db record.DB, id int64, quantity int32) (Product, bool, error) {
	if quantity <= 0 {
		return Product{}, false, errors.New("reservation quantity must be positive")
	}
	available := Products.Where(Products.ID.Eq(id), Products.InventoryCount.Gte(quantity))
	rows, err := Products.UpdateCountersWhere(ctx, db, available, record.Add(Products.InventoryCount, -quantity), record.Touch(Products.UpdatedAt))
	if err != nil || len(rows) == 0 {
		return Product{}, false, err
	}
	return rows[0], true, nil
}
