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

// Locations edits stock, pack sizes and warehouse aisles. Mount behind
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
	Packs       []packRow
	count       int64
}

type locationRow struct {
	submitted                            int
	Scope, Region, Code, Original, Aisle string
	Existing                             bool
	ID                                   int64
	Form                                 web.Form[inventory.Placement]
	remove, change                       bool
	Added                                bool
}

var locationsPage = template.Must(web.Templates().Parse(`{{define "locations"}}<!doctype html>
<title>Stock for {{.Name}}</title>
<h1>{{.Name}}</h1>
<form method="post">
{{template "csrf" .}}
<input type="hidden" name="product[lock_version]" value="{{.Version}}">
{{template "controls" .Form}}
{{range .Rows}}
{{if not .Existing}}<button type="button" hidden data-add>Add {{.Region}} / {{.Code}}</button>{{end}}
<fieldset{{if .Added}} data-added{{end}}><legend>{{.Region}} / {{.Code}}</legend>
<input type="hidden" name="{{.Scope}}[original]" value="{{.Original}}">
{{if .Existing}}<input type="hidden" name="{{.Scope}}[id]" value="{{.ID}}">{{end}}
{{template "controls" .Form}}
{{if not .Existing}}<button type="button" hidden data-cancel>Cancel addition</button>{{end}}
</fieldset>
{{end}}
<section id="packs"><h2>Pack sizes</h2>
{{range .Packs}}<fieldset data-scope="{{.Scope}}"><legend>Pack</legend>
{{if .ID}}<input type="hidden" name="{{.Scope}}[id]" value="{{.ID}}">{{end}}
{{template "controls" .Form}}
{{range .Barcodes}}<div data-barcode>
{{if .ID}}<input type="hidden" name="{{.Scope}}[id]" value="{{.ID}}">{{end}}
{{template "controls" .Form}}
{{if not .ID}}<button type="button" data-drop-code>Discard barcode</button>{{end}}
</div>{{end}}
<button type="button" hidden data-add-code>Add barcode</button>
{{if not .ID}}<button type="button" data-discard>Discard pack</button>{{end}}
</fieldset>{{end}}
<template id="new-pack"><fieldset><legend>Pack</legend>
<label>Pack label <input data-field="label"></label>
<label>Units per pack <input data-field="units" inputmode="numeric"></label>
<button type="button" data-add-code>Add barcode</button>
<button type="button" data-discard>Discard pack</button>
</fieldset></template>
<template id="new-code"><div data-barcode>
<label>Barcode <input inputmode="numeric"></label>
<button type="button" data-drop-code>Discard barcode</button>
</div></template>
<button type="button" hidden id="add-pack" data-limit="{{.PackLimit}}">Add pack</button></section>
<button>Save</button></form>
<script>
const codeLimit = {{.BarcodeLimit}}
function refreshCodes(row) {
  const button = row.querySelector("[data-add-code]")
  button.hidden = false
  const count = row.querySelectorAll("[data-barcode]").length
  button.disabled = count >= codeLimit
  row.dataset.nextCode ??= count
}
const packs = document.querySelector("#packs")
const addPack = document.querySelector("#add-pack")
let packIndex = packs.querySelectorAll("fieldset").length
function refreshPackLimit() {
  addPack.disabled = packs.querySelectorAll("fieldset").length >= Number(addPack.dataset.limit)
}
for (const row of packs.querySelectorAll("fieldset")) refreshCodes(row)
addPack.hidden = false
refreshPackLimit()
addPack.onclick = () => {
  const row = document.querySelector("#new-pack").content.firstElementChild.cloneNode(true)
  const scope = "product[packs_attributes][" + packIndex++ + "]"
  for (const input of row.querySelectorAll("input")) input.name = scope + "[" + input.dataset.field + "]"
  row.dataset.scope = scope
  refreshCodes(row)
  addPack.before(row)
  refreshPackLimit()
  row.querySelector("input").focus()
}
packs.onclick = event => {
  const row = event.target.closest("fieldset")
  if (event.target.matches("[data-add-code]")) {
    const code = document.querySelector("#new-code").content.firstElementChild.cloneNode(true)
    const input = code.querySelector("input")
    input.name = row.dataset.scope + "[barcodes_attributes][" + row.dataset.nextCode++ + "][code]"
    event.target.before(code)
    refreshCodes(row)
    input.focus()
  } else if (event.target.matches("[data-drop-code]")) {
    event.target.closest("[data-barcode]").remove()
    refreshCodes(row)
  } else if (event.target.matches("[data-discard]")) {
    event.target.closest("fieldset").remove()
    refreshPackLimit()
  }
}
let next = document.querySelectorAll("fieldset").length
for (const add of document.querySelectorAll("[data-add]")) {
  const row = add.nextElementSibling
  const cancel = row.querySelector("[data-cancel]")
  cancel.hidden = false
  function discard() {
    row.remove()
    add.hidden = false
  }
  cancel.onclick = () => { discard(); add.focus() }
  add.onclick = () => {
    const index = "[" + next++ + "]"
    for (const input of row.querySelectorAll("input")) {
      input.name = input.name.replace(/\[\d+\]/, index)
    }
    const aisle = row.querySelector('input:not([type=hidden])')
    aisle.value = ""
    add.hidden = true
    add.after(row)
    aisle.focus()
  }
  if (!row.hasAttribute("data-added")) discard()
}
</script>{{end}}`))

var stockFields = params.Permit(inventory.Products.InventoryCount)

// A file-only key disappears from PostForm and could look like omission.
func hasLocationFile(r *http.Request) bool {
	if r.MultipartForm == nil {
		return false
	}
	for key := range r.MultipartForm.File {
		if key == "product[inventory_count]" || key == "product[lock_version]" || strings.HasPrefix(key, "product[placements_attributes]") || strings.HasPrefix(key, packScope) {
			return true
		}
	}
	return false
}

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
		w.Header().Add("Vary", "Accept")
		format := web.Negotiate(r, web.HTML, web.JSON)
		if format == "" {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		if hasLocationFile(r) {
			http.Error(w, "Unexpected file in location edit.", http.StatusBadRequest)
			return
		}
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
		var issues model.Errors[inventory.Product]
		switch {
		case err == nil:
			if format == web.JSON {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			http.Redirect(w, r, r.URL.Path, 303)
			return
		case report.Single(err) && errors.Is(err, record.ErrStale):
			http.Error(w, "Stock, locations or packs changed. Reload before editing.", 409)
			return
		case report.Single(err) && errors.As(err, &issues):
			if format == web.JSON {
				w.Header().Set("Content-Type", web.JSON)
				w.WriteHeader(422)
				json.NewEncoder(w).Encode(issues)
				return
			}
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
	p.Packs, err = inventory.Packs.Where(inventory.Packs.ProductID.Eq(id)).Order(inventory.Packs.ID.Asc()).
		Preload(inventory.Packs.Barcodes.Order(inventory.Barcodes.ID.Asc())).All(ctx, db)
	if err != nil {
		return p, err
	}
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

// HTML follows the loaded rows. A JSON client still has the submitted
// collections, including blank additions and rows marked for removal.
func (page *locationPage) validationErrors() model.Errors[inventory.Product] {
	var issues model.Errors[inventory.Product]
	issues.Import("", page.Form.Issues...)
	for i := range page.Rows {
		row := &page.Rows[i]
		if len(row.Form.Issues) > 0 {
			issues.Import(fmt.Sprintf("placements[%d]", row.submitted), row.Form.Issues...)
		}
	}
	for i := range page.Packs {
		pack := &page.Packs[i]
		if len(pack.Form.Issues) > 0 {
			issues.Import(fmt.Sprintf("packs[%d]", pack.submitted), pack.Form.Issues...)
		}
		for j := range pack.Barcodes {
			b := &pack.Barcodes[j]
			if len(b.Form.Issues) > 0 {
				issues.Import(fmt.Sprintf("packs[%d].barcodes[%d]", pack.submitted, b.submitted), b.Form.Issues...)
			}
		}
	}
	return issues
}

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
	submitted, err := page.placements(values)
	if err != nil {
		return err
	}
	for i := range page.Rows {
		row := &page.Rows[i]
		if !row.bind(submitted) {
			valid = false
		}
	}
	packsOK, err := page.bindPacks(product, values)
	if err != nil {
		return err
	}
	if !valid || !packsOK {
		return page.validationErrors()
	}
	return nil
}

// An index groups controls. It never selects a warehouse or sizes a slice.
// Match the original slot against the current catalog, then re-key its
// controls for redisplay in the current warehouse order.
func (page *locationPage) placements(values url.Values) (url.Values, error) {
	if values == nil {
		return nil, nil
	}
	scopes := map[string]int{}
	groups := scopeSet{}
	for key := range values {
		tail, ok := strings.CutPrefix(key, "product[placements_attributes]")
		if !ok {
			continue
		}
		_, field, err := groups.add(key, tail, len(page.Rows))
		if err != nil {
			return nil, err
		}
		switch field {
		case "[original]", "[aisle]", "[id]", "[_destroy]":
		default:
			return nil, record.ErrStale
		}
	}
	ordered := groups.ordered()
	for i, scope := range ordered {
		original, err := params.Scalar[string](values[scope+"[original]"])
		if _, duplicate := scopes[original]; err != nil || duplicate {
			return nil, record.ErrStale
		}
		scopes[original] = i
	}
	submitted := make(url.Values, len(scopes)*2)
	for i := range page.Rows {
		row := &page.Rows[i]
		position, ok := scopes[row.Original]
		if !ok {
			continue
		}
		delete(scopes, row.Original)
		row.submitted = position
		scope := ordered[row.submitted]
		if !row.Existing && (values.Has(scope+"[id]") || values.Has(scope+"[_destroy]")) {
			return nil, record.ErrStale
		}
		submitted[row.Scope+"[aisle]"] = values[scope+"[aisle]"]
		if row.Existing {
			id, err := params.Scalar[int64](values[scope+"[id]"])
			if err != nil || id != row.ID {
				return nil, record.ErrStale
			}
			submitted[row.Scope+"[_destroy]"] = values[scope+"[_destroy]"]
		}
	}
	if len(scopes) != 0 {
		return nil, record.ErrStale
	}
	return submitted, nil
}

func (row *locationRow) bind(values url.Values) bool {
	if !values.Has(row.Scope + "[aisle]") {
		values = nil
	}
	row.Added = values != nil && !row.Existing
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
	packsChanged, err := page.savePacks(ctx, tx, product)
	if err != nil {
		return err
	}
	if (changed || packsChanged) && !stockChanged {
		_, err := inventory.Products.Touch(ctx, tx, product.ID, product.LockVersion)
		return err
	}
	return nil
}
