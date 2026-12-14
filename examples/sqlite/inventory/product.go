package inventory

import (
	"context"
	"strings"

	"grail/model"
	"grail/record"
	"grail/record/sqlite"
)

type ProductInput struct {
	Name           string
	InventoryCount int64
}

func (in ProductInput) Validate() model.Errors[Product] {
	var errs model.Errors[Product]
	errs.Require(Products.Name, in.Name, "Enter a product name.")
	if in.InventoryCount < 0 || in.InventoryCount > 2147483647 {
		errs.Add(Products.InventoryCount, "Stock must be between 0 and 2147483647.")
	}
	return errs
}

func (in ProductInput) Create(ctx context.Context, db sqlite.DB) (Product, error) {
	if err := in.Validate().Err(); err != nil {
		return Product{}, err
	}
	product := Products.New()
	product.Name, product.InventoryCount = strings.TrimSpace(in.Name), in.InventoryCount
	return Products.Save(ctx, db, product)
}

func (in ProductInput) Update(ctx context.Context, db sqlite.DB, old Product) (Product, error) {
	if err := in.Validate().Err(); err != nil {
		return Product{}, err
	}
	var fields record.Row[Product]
	if name := strings.TrimSpace(in.Name); name != old.Name {
		fields = append(fields, Products.Name.Set(name))
	}
	if in.InventoryCount != old.InventoryCount {
		fields = append(fields, Products.InventoryCount.Set(in.InventoryCount))
	}
	return Products.Update(ctx, db, old.ID, old.LockVersion, fields...)
}
