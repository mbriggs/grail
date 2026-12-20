package sqlite

import (
	"context"
	"regexp"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
)

const maxBarcodes = 8

func (locationPage) BarcodeLimit() int { return maxBarcodes }

var barcodeDigits = regexp.MustCompile(`^[0-9]{1,32}$`)

type barcodeFields struct {
	Code string `form:"code" label:"Barcode"`
}

func (in barcodeFields) Validate() model.Errors[inventory.Barcode] {
	var issues model.Errors[inventory.Barcode]
	if !barcodeDigits.MatchString(in.Code) {
		issues.Add(inventory.Barcodes.Code, "Enter 1 to 32 digits.")
	}
	return issues
}

var barcodeForms = web.ChildRecordForm[inventory.Barcode, barcodeFields](web.ChildOptions{
	Name: "barcodes", Limit: maxBarcodes, Remove: "Remove barcode",
})

func (r packRow) saveBarcodes(ctx context.Context, tx *sqlite.Tx, pack inventory.Pack) (bool, error) {
	children := inventory.Packs.Barcodes.For(&pack)
	b := inventory.Barcodes
	changed := false
	for _, row := range r.Barcodes {
		if !row.Changed {
			continue
		}
		var n int64
		var err error
		switch {
		case row.ID == 0:
			_, err = children.Create(ctx, tx, b.Code.Set(row.Input.Code))
		case row.Remove:
			n, err = children.Where(b.ID.Eq(row.ID)).DeleteAll(ctx, tx)
		default:
			n, err = children.Where(b.ID.Eq(row.ID)).UpdateAll(ctx, tx, b.Code.Set(row.Input.Code))
		}
		if err != nil {
			return false, err
		}
		if row.ID != 0 && n != 1 {
			return false, sqlite.ErrStale
		}
		changed = true
	}
	return changed, nil
}
