package sqlite

import (
	"context"
	"net/url"
	"strings"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	record "github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
)

const packScope = "product[packs_attributes]"
const maxPacks = 32

func (locationPage) PackLimit() int { return maxPacks }

var packForms = web.ChildForms[inventory.Pack]{
	ID: func(p inventory.Pack) int64 { return p.ID },
	Rows: params.Indexed{
		IssueName: "packs",
		Limit:     maxPacks,
		Fields:    []string{"id", "label", "units", "_destroy"},
		Nested:    map[string]params.Indexed{"barcodes_attributes": barcodeForms.Rows},
	},
}

type packRow struct {
	web.Child[inventory.Pack]
	Barcodes []barcodeRow
	label    string
	units    int64
	change   bool
}

func (r *packRow) bind() {
	old, p := r.Original, inventory.Packs
	r.label = strings.TrimSpace(web.Text(&r.Form, p.Label, "Pack label", old.Label))
	r.units = web.Integer(&r.Form, p.Units, "Units per pack", old.Units)
	r.Removal("Remove pack")
	r.change = r.Submitted != nil && (r.Remove || old.Label != r.label || old.Units != r.units)
	var issues model.Errors[inventory.Pack]
	if r.Submitted != nil && !r.Remove {
		issues.Require(p.Label, r.label, "Enter a pack label.")
		if r.units < 1 || r.units > 2147483647 {
			issues.Add(p.Units, "Enter a positive pack size.")
		}
	}
	r.Form.AddErrors(issues)
}

func (page *locationPage) bindPacks(product inventory.Product, v url.Values, issues *model.Errors[inventory.Product]) error {
	packs, err := packForms.Parse(packScope, product.Packs, v)
	if err != nil {
		return record.ErrStale
	}
	for _, child := range packs {
		r := packRow{Child: child}
		r.bind()
		issues.Import(r.Submitted.IssuePath(), r.Form.Issues...)
		if err := r.bindBarcodes(issues); err != nil {
			return err
		}
		page.Packs = append(page.Packs, r)
	}
	return nil
}

func (page locationPage) savePacks(ctx context.Context, tx *sqlite.Tx, product inventory.Product) (bool, error) {
	children := inventory.Products.Packs.For(&product)
	p := inventory.Packs
	changed := false
	for i, r := range page.Packs {
		var pack inventory.Pack
		if r.ID != 0 {
			pack = product.Packs[i]
		}
		var n int64
		var err error
		switch {
		case r.ID == 0:
			pack, err = children.Create(ctx, tx, p.Label.Set(r.label), p.Units.Set(r.units))
		case r.Remove:
			n, err = children.Where(p.ID.Eq(r.ID)).DeleteAll(ctx, tx)
		case r.change:
			n, err = children.Where(p.ID.Eq(r.ID)).UpdateAll(ctx, tx, p.Label.Set(r.label), p.Units.Set(r.units))
		}
		if err != nil {
			return false, err
		}
		if r.ID != 0 && r.change && n != 1 {
			return false, record.ErrStale
		}
		changed = changed || r.change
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
