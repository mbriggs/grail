package sqlite

import (
	"context"
	"net/http"
	"strings"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
)

const packScope = "product[packs_attributes]"
const maxPacks = 32

func (locationPage) PackLimit() int { return maxPacks }

type packFields struct {
	Label string `form:"label" label:"Pack label"`
	Units int64  `form:"units" label:"Units per pack"`
}

func (in *packFields) Validate() model.Errors[inventory.Pack] {
	in.Label = strings.TrimSpace(in.Label)
	var issues model.Errors[inventory.Pack]
	issues.Require(inventory.Packs.Label, in.Label, "Enter a pack label.")
	if in.Units < 1 || in.Units > 2147483647 {
		issues.Add(inventory.Packs.Units, "Enter a positive pack size.")
	}
	return issues
}

var packForms = web.ChildRecordForm[inventory.Pack, packFields](web.ChildOptions{
	Name: "packs", Limit: maxPacks, Remove: "Remove pack",
	Nested: map[string]params.Indexed{"barcodes_attributes": barcodeForms.Rows()},
})

type packRow struct {
	web.ChildRecord[inventory.Pack, packFields]
	Barcodes []web.ChildRecord[inventory.Barcode, barcodeFields]
}

func (page *locationPage) bindPacks(product inventory.Product, r *http.Request, issues *model.Errors[inventory.Product]) error {
	packs, err := packForms.Parse(packScope, product.Packs, r, issues)
	if err != nil {
		return err
	}
	for _, pack := range packs {
		prefix, rows := pack.Nested("barcodes_attributes")
		codes, err := barcodeForms.Bind(prefix, pack.Original.Barcodes, rows, pack.Remove, issues)
		if err != nil {
			return err
		}
		page.Packs = append(page.Packs, packRow{pack, codes})
	}
	return nil
}

func (page locationPage) savePacks(ctx context.Context, tx *sqlite.Tx, product inventory.Product) (bool, error) {
	children := inventory.Products.Packs.For(&product)
	p := inventory.Packs
	changed := false
	for _, r := range page.Packs {
		pack := r.Original
		var n int64
		var err error
		switch {
		case r.ID == 0:
			pack, err = children.Create(ctx, tx, p.Label.Set(r.Input.Label), p.Units.Set(r.Input.Units))
		case r.Remove:
			n, err = children.Where(p.ID.Eq(r.ID)).DeleteAll(ctx, tx)
		case r.Changed:
			n, err = children.Where(p.ID.Eq(r.ID)).UpdateAll(ctx, tx, p.Label.Set(r.Input.Label), p.Units.Set(r.Input.Units))
		}
		if err != nil {
			return false, err
		}
		if r.ID != 0 && r.Changed && n != 1 {
			return false, sqlite.ErrStale
		}
		changed = changed || r.Changed
		if !r.Remove {
			saved, err := r.saveBarcodes(ctx, tx, pack)
			if err != nil {
				return false, err
			}
			changed = changed || saved
		}
	}
	return changed, nil
}
