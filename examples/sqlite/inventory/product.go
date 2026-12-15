package inventory

import (
	"context"
	"errors"
	"strings"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record/sqlite"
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

// Update takes a clean, loaded product. The input owns the edits and
// stock notifications compare the original count with the saved count.
func (in ProductInput) Update(ctx context.Context, db sqlite.DB, old Product) (Product, error) {
	if err := in.Validate().Err(); err != nil {
		return Product{}, err
	}
	if old.revision == nil || old.revision == &draftProduct || Products.Changes(old).Any() {
		return Product{}, errors.New("update requires an unmodified loaded product")
	}
	old.Name, old.InventoryCount = strings.TrimSpace(in.Name), in.InventoryCount
	return Products.Save(ctx, db, old)
}
