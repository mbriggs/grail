package sqlite

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
)

const packScope = "product[packs_attributes]"
const maxPacks = 32

func (locationPage) PackLimit() int { return maxPacks }

var barcodeField = regexp.MustCompile(`^\[(0|[1-9][0-9]*)\]\[barcodes_attributes\]\[(0|[1-9][0-9]*)\]\[(id|code|_destroy)\]$`)

var indexedField = regexp.MustCompile(`^\[(0|[1-9][0-9]*)\]\[([a-z_]+)\]$`)

// Each index groups one row. Never use it as an ID or allocate by its value.
// Count submitted rows before rejecting blank additions.
func indexedScopes(values url.Values, prefix string, limit int, fields ...string) ([]string, error) {
	seen := map[string]bool{}
	var scopes []string
	for key := range values {
		tail, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		m := indexedField.FindStringSubmatch(tail)
		if m == nil && prefix == packScope {
			m = barcodeField.FindStringSubmatch(tail)
			if m == nil {
				return nil, record.ErrStale
			}
		} else if m == nil || !slices.Contains(fields, m[2]) {
			return nil, record.ErrStale
		}
		if !seen[m[1]] {
			if len(scopes) >= limit {
				return nil, record.ErrStale
			}
			seen[m[1]] = true
			scopes = append(scopes, prefix+"["+m[1]+"]")
		}
	}
	slices.SortFunc(scopes, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	return scopes, nil
}

type packRow struct {
	Scope          string
	source         string
	Barcodes       []barcodeRow
	ID             int64
	Form           web.Form[inventory.Pack]
	label          string
	units          int64
	remove, change bool
}

func (r *packRow) bind(i int, old inventory.Pack, values url.Values) bool {
	r.Scope = fmt.Sprintf("%s[%d]", packScope, i)
	r.Form = web.NewForm[inventory.Pack](r.Scope, "", 0, values)
	p := inventory.Packs
	r.label = strings.TrimSpace(web.Text(&r.Form, p.Label, "Pack label", old.Label))
	r.units = web.Integer(&r.Form, p.Units, "Units per pack", old.Units)
	if r.ID != 0 {
		r.remove = web.Checkbox(&r.Form, model.Field[inventory.Pack, bool]("_destroy"), "Remove pack", false)
	}
	r.change = values != nil && (r.remove || old.Label != r.label || old.Units != r.units)
	var issues model.Errors[inventory.Pack]
	if values != nil && !r.remove {
		issues.Require(p.Label, r.label, "Enter a pack label.")
		if r.units < 1 || r.units > 2147483647 {
			issues.Add(p.Units, "Enter a positive pack size.")
		}
	}
	return r.Form.Valid(issues)
}

func (page *locationPage) bindPacks(product inventory.Product, v url.Values) (bool, error) {
	scopes, err := indexedScopes(v, packScope, maxPacks, "id", "label", "units", "_destroy")
	if err != nil {
		return false, err
	}
	rows := make(map[int64]int)
	for i, p := range product.Packs {
		rows[p.ID] = i
		page.Packs = append(page.Packs, packRow{ID: p.ID})
		page.Packs[i].bind(i, p, nil)
	}
	valid := true
	for _, scope := range scopes {
		id, err := childID(v[scope+"[id]"])
		if err != nil {
			return false, err
		}
		i, owned := rows[id]
		if id != 0 && !owned {
			return false, record.ErrStale
		}
		delete(rows, id)
		var old inventory.Pack
		if owned {
			old = product.Packs[i]
		} else {
			i = len(page.Packs)
		}
		values, ignore, err := packValues(v, scope, i, old)
		if err != nil {
			return false, err
		}
		if ignore {
			continue
		}
		if !owned {
			if len(page.Packs) >= maxPacks {
				return false, record.ErrStale
			}
			page.Packs = append(page.Packs, packRow{})
		}
		page.Packs[i].source = scope
		if !page.Packs[i].bind(i, old, values) {
			valid = false
		}
	}
	for i := range page.Packs {
		var codes []inventory.Barcode
		if i < len(product.Packs) {
			codes = product.Packs[i].Barcodes
		}
		ok, err := page.Packs[i].bindBarcodes(codes, v)
		if err != nil {
			return false, err
		}
		valid = valid && ok
	}
	return valid, nil
}

func childID(raw []string) (int64, error) {
	if len(raw) == 0 || len(raw) == 1 && raw[0] == "" {
		return 0, nil
	}
	id, err := params.Scalar[int64](raw)
	if err != nil || id < 1 {
		return 0, record.ErrStale
	}
	return id, nil
}

func packValues(v url.Values, scope string, i int, old inventory.Pack) (url.Values, bool, error) {
	dest := fmt.Sprintf("%s[%d]", packScope, i)
	out := url.Values{}
	remove, err := destroyValue(v[scope+"[_destroy]"])
	if err != nil {
		return nil, false, err
	}
	out.Set(dest+"[_destroy]", "0")
	if remove {
		out.Add(dest+"[_destroy]", "1")
	}
	blank := true
	for _, name := range []string{"[label]", "[units]"} {
		raw := v[scope+name]
		if len(raw) > 1 {
			return nil, false, record.ErrStale
		}
		if len(raw) == 1 && strings.TrimSpace(raw[0]) != "" {
			blank = false
		}
		if old.ID != 0 && (remove || len(raw) == 0) {
			if name == "[label]" {
				raw = []string{old.Label}
			} else {
				raw = []string{strconv.FormatInt(old.Units, 10)}
			}
		}
		out[dest+name] = raw
	}
	if old.ID == 0 && blank && !remove {
		for key := range v {
			if strings.HasPrefix(key, scope+"[barcodes_attributes]") {
				blank = false
				break
			}
		}
	}
	return out, old.ID == 0 && (blank || remove), nil
}

func (page locationPage) savePacks(ctx context.Context, tx *sqlite.Tx, product inventory.Product) (bool, error) {
	children := inventory.Products.Packs.For(product)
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
		case r.remove:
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
		if !r.remove {
			saved, err := r.saveBarcodes(ctx, tx, pack)
			if err != nil {
				return false, err
			}
			changed = changed || saved
		}
	}
	return changed, nil
}
