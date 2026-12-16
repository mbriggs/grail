package sqlite

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
)

const maxBarcodes = 8

func (locationPage) BarcodeLimit() int { return maxBarcodes }

var barcodeDigits = regexp.MustCompile(`^[0-9]{1,32}$`)

func destroyValue(raw []string) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}
	var remove bool
	var err error
	if len(raw) == 1 {
		remove, err = params.Scalar[bool](raw)
	} else {
		remove, err = params.Checkbox(raw)
	}
	if err != nil {
		return false, record.ErrStale
	}
	return remove, nil
}

type barcodeRow struct {
	Scope          string
	ID             int64
	Form           web.Form[inventory.Barcode]
	code           string
	change, remove bool
}

func (r *packRow) bindBarcodes(old []inventory.Barcode, v url.Values) (bool, error) {
	// Match IDs only inside this pack, including deletes. Omitted rows
	// retain their original values and positions on redisplay.
	rows := map[int64]int{}
	for i, b := range old {
		rows[b.ID] = i
		r.Barcodes = append(r.Barcodes, barcodeRow{ID: b.ID, code: b.Code})
	}
	var scopes []string
	if r.source != "" {
		var err error
		scopes, err = indexedScopes(v, r.source+"[barcodes_attributes]", maxBarcodes, "id", "code", "_destroy")
		if err != nil {
			return false, err
		}
	}
	for _, scope := range scopes {
		id, err := childID(v[scope+"[id]"])
		if err != nil {
			return false, err
		}
		remove, err := destroyValue(v[scope+"[_destroy]"])
		if err != nil {
			return false, err
		}
		raw := v[scope+"[code]"]
		if len(raw) > 1 {
			return false, record.ErrStale
		}
		code := v.Get(scope + "[code]")
		if id == 0 {
			if remove || r.remove || strings.TrimSpace(code) == "" {
				continue
			}
			if len(r.Barcodes) >= maxBarcodes {
				return false, record.ErrStale
			}
			r.Barcodes = append(r.Barcodes, barcodeRow{code: code, change: true})
			continue
		}
		i, ok := rows[id]
		if !ok {
			return false, record.ErrStale
		}
		delete(rows, id)
		b := &r.Barcodes[i]
		b.remove = remove
		if !remove && !r.remove && len(raw) == 1 {
			b.code = code
		}
		b.change = remove || b.code != old[i].Code
	}
	valid := true
	for i := range r.Barcodes {
		b := &r.Barcodes[i]
		b.Scope = fmt.Sprintf("%s[barcodes_attributes][%d]", r.Scope, i)
		b.Form = web.NewForm[inventory.Barcode](b.Scope, "", 0, nil)
		web.Text(&b.Form, inventory.Barcodes.Code, "Barcode", b.code)
		if b.ID != 0 {
			web.Checkbox(&b.Form, model.Field[inventory.Barcode, bool]("_destroy"), "Remove barcode", b.remove)
		}
		var issues model.Errors[inventory.Barcode]
		if !barcodeDigits.MatchString(b.code) {
			issues.Add(inventory.Barcodes.Code, "Enter 1 to 32 digits.")
		}
		if !b.Form.Valid(issues) {
			valid = false
		}
	}
	return valid, nil
}

func (r packRow) saveBarcodes(ctx context.Context, tx *sqlite.Tx, pack inventory.Pack) (bool, error) {
	children := inventory.Packs.Barcodes.For(pack)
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
		case row.remove:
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
