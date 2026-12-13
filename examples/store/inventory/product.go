package inventory

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"grail/model"
	"grail/record"
)

func (p Product) InStock() bool { return p.InventoryCount > 0 }

type ProductInput struct {
	Name           string
	InventoryCount int32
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
}

func validateStock(errs *model.Errors[Product], count int32) {
	if count < 0 {
		errs.Add(Products.InventoryCount, "Stock cannot be negative.")
	}
}

func (p ProductInput) fields(old *Product) record.Row[Product] {
	var fields record.Row[Product]
	if name := strings.TrimSpace(p.Name); old == nil || name != old.Name {
		fields = append(fields, Products.Name.Set(name))
	}
	if old == nil || p.InventoryCount != old.InventoryCount {
		fields = append(fields, Products.InventoryCount.Set(p.InventoryCount))
	}
	return fields
}

func (p ProductInput) Save(ctx context.Context, db record.Database, id int64) (Product, error) {
	return p.save(ctx, db, id, nil)
}

// SaveIfCurrent compares the submitted version including the initial zero.
func (p ProductInput) SaveIfCurrent(ctx context.Context, db record.Database, id int64, version int64) (Product, error) {
	return p.save(ctx, db, id, &version)
}

func (p ProductInput) save(ctx context.Context, db record.Database, id int64, version *int64) (Product, error) {
	if err := p.Validate().Err(); err != nil {
		return Product{}, err
	}
	if id == 0 {
		return CreateProduct(ctx, db, p.fields(nil)...)
	}
	return saveProductEdit(ctx, db, id, version, p.fields)
}

// Build assignments against the locked row. Derive notifications from the
// returned row so a database trigger can still change the outcome.
func saveProductEdit(ctx context.Context, db record.Database, id int64, version *int64, propose func(*Product) record.Row[Product]) (Product, error) {
	return record.Transaction(ctx, db, func(tx pgx.Tx) (Product, error) {
		old, err := Products.Where(Products.ID.Eq(id)).ForUpdate().First(ctx, tx)
		if err != nil {
			return Product{}, err
		}
		if version != nil && *version != old.LockVersion {
			return Product{}, ErrStale
		}
		fields := propose(&old)
		if len(fields) == 0 {
			return old, nil
		}
		saved, err := UpdateProduct(ctx, tx, id, old.LockVersion, fields...)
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
	rows, err := UpdateProductCountersWhere(ctx, db, available, record.Add(Products.InventoryCount, -quantity), record.Touch(Products.UpdatedAt))
	if err != nil || len(rows) == 0 {
		return Product{}, false, err
	}
	return rows[0], true, nil
}
