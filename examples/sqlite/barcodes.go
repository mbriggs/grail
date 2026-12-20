package sqlite

import (
	"context"
	"regexp"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	record "github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
)

const maxBarcodes = 8

func (locationPage) BarcodeLimit() int { return maxBarcodes }

var barcodeDigits = regexp.MustCompile(`^[0-9]{1,32}$`)

var barcodeForms = web.ChildForms[inventory.Barcode]{
	ID:   func(b inventory.Barcode) int64 { return b.ID },
	Rows: params.Indexed{IssueName: "barcodes", Limit: maxBarcodes, Fields: []string{"id", "code", "_destroy"}},
}

type barcodeRow struct {
	web.Child[inventory.Barcode]
	code   string
	change bool
}

func (r *packRow) bindBarcodes(all *model.Errors[inventory.Product]) error {
	prefix, rows := r.Nested("barcodes_attributes")
	codes, err := barcodeForms.Bind(prefix, r.Original.Barcodes, rows, r.Remove)
	if err != nil {
		return record.ErrStale
	}
	for _, child := range codes {
		b := barcodeRow{Child: child}
		b.code = web.Text(&b.Form, inventory.Barcodes.Code, "Barcode", b.Original.Code)
		b.Removal("Remove barcode")
		b.change = b.Remove || b.code != b.Original.Code
		var issues model.Errors[inventory.Barcode]
		if b.Submitted != nil && !b.Remove && !r.Remove && !barcodeDigits.MatchString(b.code) {
			issues.Add(inventory.Barcodes.Code, "Enter 1 to 32 digits.")
		}
		b.Form.AddErrors(issues)
		all.Import(b.Submitted.IssuePath(), b.Form.Issues...)
		r.Barcodes = append(r.Barcodes, b)
	}
	return nil
}

func (r packRow) saveBarcodes(ctx context.Context, tx *sqlite.Tx, pack inventory.Pack) (bool, error) {
	children := inventory.Packs.Barcodes.For(&pack)
	b := inventory.Barcodes
	changed := false
	for _, row := range r.Barcodes {
		if !row.change {
			continue
		}
		var n int64
		var err error
		switch {
		case row.ID == 0:
			_, err = children.Create(ctx, tx, b.Code.Set(row.code))
		case row.Remove:
			n, err = children.Where(b.ID.Eq(row.ID)).DeleteAll(ctx, tx)
		default:
			n, err = children.Where(b.ID.Eq(row.ID)).UpdateAll(ctx, tx, b.Code.Set(row.code))
		}
		if err != nil {
			return false, err
		}
		if row.ID != 0 && n != 1 {
			return false, record.ErrStale
		}
		changed = true
	}
	return changed, nil
}
