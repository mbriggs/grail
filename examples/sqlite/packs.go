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
	Barcodes []web.ChildRecord[inventory.Barcode, barcodeFields]
	web.ChildRecord[inventory.Pack, packFields]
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
		page.Packs = append(page.Packs, packRow{ChildRecord: pack, Barcodes: codes})
	}
	return nil
}

func (page locationPage) savePacks(ctx context.Context, tx *sqlite.Tx, product inventory.Product) (bool, error) {
	packs := inventory.Products.Packs.For(&product)
	p, b := inventory.Packs, inventory.Barcodes
	changed := false
	for _, row := range page.Packs {
		pack := row.Original
		if row.Changed {
			var err error
			pack, err = packs.Sync(ctx, tx, row.Existing(), row.Remove, p.Label.Set(row.Input.Label), p.Units.Set(row.Input.Units))
			if err != nil {
				return false, err
			}
			changed = true
		}
		if row.Remove {
			continue
		}
		codes := p.Barcodes.For(&pack)
		for _, code := range row.Barcodes {
			if !code.Changed {
				continue
			}
			if _, err := codes.Sync(ctx, tx, code.Existing(), code.Remove, b.Code.Set(code.Input.Code)); err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, nil
}
