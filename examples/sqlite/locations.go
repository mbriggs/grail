package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

// Locations edits stock and the aisle at each warehouse. Mount behind
// staff authorization for the product and all warehouses in this shop.
func (s Stock) Locations() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products/{id}/locations", s.locations)
	mux.HandleFunc("POST /products/{id}/locations", s.locations)
	return web.Forms(mux)
}

type locationPage struct {
	Token, Name string
	Version     int64
	Form        web.Form[inventory.Product]
	Rows        []locationRow
	count       int64
}

type locationRow struct {
	Scope, Region, Code, Original, Aisle string
	Existing                             bool
	ID                                   int64
	Form                                 web.Form[inventory.Placement]
	remove, change                       bool
}

var locationsPage = template.Must(web.Templates().Parse(`{{define "locations"}}<!doctype html>
<title>Stock for {{.Name}}</title>
<h1>{{.Name}}</h1>
<form method="post">
{{template "csrf" .}}
<input type="hidden" name="product[lock_version]" value="{{.Version}}">
{{template "controls" .Form}}
{{range .Rows}}
<fieldset><legend>{{.Region}} / {{.Code}}</legend>
<input type="hidden" name="{{.Scope}}[original]" value="{{.Original}}">
{{if .Existing}}<input type="hidden" name="{{.Scope}}[id]" value="{{.ID}}">{{end}}
{{template "controls" .Form}}
</fieldset>
{{end}}
<button>Save</button></form>{{end}}`))

var stockFields = params.Permit(inventory.Products.InventoryCount)

func (s Stock) locations(w http.ResponseWriter, r *http.Request) {
	id, err := web.ID(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	ctx := r.Context()
	var page locationPage
	status := 200
	if r.Method == http.MethodPost {
		_, err = sqlite.Transaction(ctx, s.DB, func(tx *sqlite.Tx) (bool, error) {
			product, err := page.load(ctx, tx, id)
			if err != nil {
				return false, err
			}
			if err = page.bind(product, r.PostForm); err != nil {
				return false, err
			}
			return true, s.saveLocations(ctx, tx, product, page)
		})
		switch {
		case err == nil:
			http.Redirect(w, r, r.URL.Path, 303)
			return
		case report.Single(err) && errors.Is(err, record.ErrStale):
			http.Error(w, "Stock or locations changed. Reload before editing.", 409)
			return
		case report.Single(err) && errors.Is(err, errLocationInput):
			status = 422
			err = nil
		}
	} else {
		var product inventory.Product
		product, err = page.load(ctx, s.DB, id)
		if err == nil {
			err = page.bind(product, nil)
		}
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	page.Token = web.Token(r)
	var out bytes.Buffer
	if err := locationsPage.ExecuteTemplate(&out, "locations", page); err != nil {
		web.Failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	out.WriteTo(w)
}

// Warehouse region has SQLite NOCASE collation. Let the parent column
// match imported placements even when the stored spelling differs.
func (page *locationPage) load(ctx context.Context, db sqlite.DB, id int64) (inventory.Product, error) {
	p, err := inventory.Products.Find(ctx, db, id)
	if err != nil {
		return p, err
	}
	page.Name, page.Version = p.Name, p.LockVersion
	rows, err := db.QueryContext(ctx, `SELECT w.region,w.code,l.id IS NOT NULL,coalesce(l.id,0),coalesce(l.aisle,'')
 FROM warehouses w LEFT JOIN placements l ON w.region=l.region AND w.code=l.warehouse_code AND l.product_id=?
 ORDER BY w.region,w.code`, id)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var row locationRow
		if err := rows.Scan(&row.Region, &row.Code, &row.Existing, &row.ID, &row.Aisle); err != nil {
			return p, err
		}
		row.Scope = fmt.Sprintf("product[placements_attributes][%d]", len(page.Rows))
		// Imports can move a placement without touching Product.LockVersion.
		// Compare the displayed slot as well as its ID under the writer lock.
		data, _ := json.Marshal([]string{row.Region, row.Code, row.Aisle})
		row.Original = fmt.Sprintf("%x", sha256.Sum256(data))
		page.Rows = append(page.Rows, row)
	}
	return p, rows.Err()
}

var errLocationInput = errors.New("invalid location input")

func (page *locationPage) bind(product inventory.Product, values url.Values) error {
	page.Form = web.Bind(stockFields, "/products", product.ID, values)
	page.count = web.Integer(&page.Form, inventory.Products.InventoryCount, "Inventory count", product.InventoryCount)
	var issues model.Errors[inventory.Product]
	if page.count < 0 || page.count > 2147483647 {
		issues.Add(inventory.Products.InventoryCount, "Enter a stock count from 0 to 2147483647.")
	}
	valid := page.Form.Valid(issues)
	if values != nil {
		version, err := params.Scalar[int64](values["product[lock_version]"])
		if err != nil || version != page.Version {
			return record.ErrStale
		}
	}
	// Each submitted row must belong to one of the displayed warehouses.
	// A whole row may be omitted. A stray ID without its row is a conflict.
	pending := make(map[string]bool)
	for key := range values {
		if strings.HasPrefix(key, "product[placements_attributes]") {
			pending[key] = true
		}
	}
	for i := range page.Rows {
		row := &page.Rows[i]
		var submitted url.Values
		if values.Has(row.Scope + "[original]") {
			if !row.matches(values) {
				return record.ErrStale
			}
			submitted = values
			delete(pending, row.Scope+"[original]")
			if row.Existing {
				delete(pending, row.Scope+"[id]")
			}
		}
		if !row.bind(submitted) {
			valid = false
		}
		for _, field := range row.Form.Fields {
			if submitted != nil {
				delete(pending, field.Name)
			}
		}
	}
	if len(pending) != 0 {
		return record.ErrStale
	}
	if !valid {
		return errLocationInput
	}
	return nil
}

func (row locationRow) matches(values url.Values) bool {
	original, err := params.Scalar[string](values[row.Scope+"[original]"])
	if err != nil || original != row.Original {
		return false
	}
	ids := values[row.Scope+"[id]"]
	if !row.Existing {
		return len(ids) == 0
	}
	id, err := params.Scalar[int64](ids)
	return err == nil && id == row.ID
}

func (row *locationRow) bind(values url.Values) bool {
	row.Form = web.NewForm[inventory.Placement](row.Scope, "", 0, values)
	aisle := strings.TrimSpace(web.Text(&row.Form, inventory.Placements.Aisle, "Aisle", row.Aisle))
	var issues model.Errors[inventory.Placement]
	if row.Existing {
		row.remove = web.Checkbox(&row.Form, model.Field[inventory.Placement, bool]("_destroy"), "Remove", false)
		if values != nil && !row.remove {
			issues.Require(inventory.Placements.Aisle, aisle, "Enter an aisle or select Remove.")
		}
	}
	row.change = values != nil && (row.remove || aisle != row.Aisle)
	row.Aisle = aisle
	return row.Form.Valid(issues)
}

func (s Stock) saveLocations(ctx context.Context, tx *sqlite.Tx, product inventory.Product, page locationPage) error {
	stockChanged := product.InventoryCount != page.count
	if stockChanged {
		if _, err := s.update(ctx, tx, product, page.count); err != nil {
			return err
		}
	}
	children := inventory.Products.Placements.For(product)
	p := inventory.Placements
	changed := false
	for _, row := range page.Rows {
		if !row.change {
			continue
		}
		changed = true
		var err error
		var n int64
		switch {
		case !row.Existing:
			_, err = children.Create(ctx, tx, p.Region.Set(row.Region), p.WarehouseCode.Set(row.Code), p.Aisle.Set(row.Aisle))
		case row.remove:
			n, err = children.Where(p.ID.Eq(row.ID)).DeleteAll(ctx, tx)
		default:
			n, err = children.Where(p.ID.Eq(row.ID)).UpdateAll(ctx, tx, p.Aisle.Set(row.Aisle))
		}
		if err != nil {
			return err
		}
		if row.Existing && n != 1 {
			return record.ErrStale
		}
	}
	if changed && !stockChanged {
		_, err := inventory.Products.Touch(ctx, tx, product.ID, product.LockVersion)
		return err
	}
	return nil
}
