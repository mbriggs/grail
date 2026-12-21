package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/json/v2"
	"errors"
	"fmt"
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
func (s Stock) Locations(db *sql.DB) http.Handler {
	handle := func(w http.ResponseWriter, r *http.Request) { s.locations(db, w, r) }
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products/{id}/locations", handle)
	mux.HandleFunc("POST /products/{id}/locations", handle)
	return web.FormProtection{}.Handler(mux)
}

type locationPage struct {
	Token, Name string
	Rows        []locationRow
	Packs       []packRow
	Form        web.Form[inventory.Product]
	Version     int64
	count       int64
}

type locationRow struct {
	Scope, Region, Code, Original, Aisle string
	Form                                 web.Form[placementEdit]
	ID                                   int64
	Existing                             bool
	remove, change                       bool
	Added                                bool
}

//go:embed templates/*.html.grail
var locationFiles embed.FS

const locationsPage web.View[struct{}, locationPage] = "templates/locations.html.grail"

var renderLocations = func() func(locationPage) ([]byte, error) {
	views, err := web.LoadViews(locationFiles, locationsPage)
	if err != nil {
		panic(err)
	}
	return web.Renderer(views.Snapshot(), locationsPage)
}()

type stockEdit struct {
	InventoryCount int64 `form:"inventory_count" label:"Inventory count"`
}

var stockFields = web.RecordForm[inventory.Product, stockEdit]("product")

// Removal is a control on the authorized slot, never a writable placement column.
type placementEdit struct {
	Aisle  string `db:"aisle" form:"aisle" label:"Aisle"`
	Remove bool   `db:"_destroy" form:"_destroy" label:"Remove"`
}

type newPlacement struct {
	Aisle string `form:"aisle" label:"Aisle"`
}

func (s Stock) locations(db sqlite.DB, w http.ResponseWriter, r *http.Request) {
	id, err := web.PathID(r, "id")
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	ctx := r.Context()
	var page locationPage
	status := 200
	if r.Method == http.MethodPost {
		w.Header().Add("Vary", "Accept")
		format := (&web.Controller{Request: r}).Negotiate(web.HTML, web.JSON)
		if format == "" {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		err = sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
			product, loadErr := page.load(ctx, tx, id)
			if loadErr != nil {
				return loadErr
			}
			if bindErr := page.bind(product, r); bindErr != nil {
				return bindErr
			}
			return s.saveLocations(ctx, tx, product, page)
		})
		var issues model.Errors[inventory.Product]
		switch {
		case err == nil:
			if format == web.JSON {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			http.Redirect(w, r, page.Form.Action+"/locations", http.StatusSeeOther)
			return
		case errors.Is(err, record.ErrStale), errors.Is(err, params.ErrRowConflict):
			http.Error(w, "Stock, locations or packs changed. Reload before editing.", http.StatusConflict)
			return
		case errors.As(err, &issues):
			if format == web.JSON {
				if writeErr := web.RenderJSON(issues, http.StatusUnprocessableEntity)(w); writeErr != nil {
					report.Send(ctx, writeErr, report.Options{Source: "stock.locations", Unhandled: true})
				}
				return
			}
			status = 422
			err = nil
		}
	} else {
		var product inventory.Product
		product, err = page.load(ctx, sqlite.Wrap(db), id)
		if err == nil {
			err = page.bind(product, nil)
		}
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	page.Token = web.Token(r)
	out, err := renderLocations(page)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if _, writeErr := w.Write(out); writeErr != nil {
		report.Send(ctx, writeErr, report.Options{Source: "stock.locations", Unhandled: true})
	}
}

func (page *locationPage) load(ctx context.Context, db record.DB, id int64) (inventory.Product, error) {
	p, err := inventory.Products.Find(ctx, db, id)
	if err != nil {
		return p, err
	}
	page.Name, page.Version = p.Name, p.LockVersion
	p.Packs, err = record.RelationOf(inventory.Packs).Where(inventory.Packs.ProductID.Eq(id)).Order(inventory.Packs.ID.Asc()).
		Preload(inventory.Packs.Barcodes.Order(inventory.Barcodes.ID.Asc())).All(ctx, db)
	if err != nil {
		return p, err
	}
	slots, err := inventory.WarehouseSlots(ctx, db, id)
	if err != nil {
		return p, err
	}
	for _, slot := range slots {
		row := locationRow{Region: slot.Region, Code: slot.Code, Aisle: slot.Aisle, Existing: slot.Existing, ID: slot.ID}
		row.Scope = fmt.Sprintf("product[placements_attributes][%d]", len(page.Rows))
		// Imports can move a placement without touching Product.LockVersion.
		// Compare the displayed slot as well as its ID under the writer lock.
		data, encodeErr := json.Marshal([]string{row.Region, row.Code, row.Aisle})
		if encodeErr != nil {
			return p, encodeErr
		}
		row.Original = fmt.Sprintf("%x", sha256.Sum256(data))
		page.Rows = append(page.Rows, row)
	}
	return p, nil
}

func (page *locationPage) bind(product inventory.Product, r *http.Request) error {
	var values url.Values
	if r != nil {
		var err error
		values, err = locationParams(r)
		if err != nil {
			return err
		}
	}
	var input stockEdit
	page.Form, input = stockFields(web.Paths("/products").Form(product.ID), product, r)
	page.count = input.InventoryCount
	var issues model.Errors[inventory.Product]
	if page.count < 0 || page.count > 2147483647 {
		issues.Add(inventory.Products.InventoryCount, "Enter a stock count from 0 to 2147483647.")
	}
	page.Form.AddErrors(issues)
	if values != nil {
		version, scalarErr := params.Scalar[int64](values["product[lock_version]"])
		if scalarErr != nil {
			return params.ErrIndexed
		}
		if version != page.Version {
			return record.ErrStale
		}
	}
	var all model.Errors[inventory.Product]
	all.Import("", page.Form.Issues...)
	if err := page.bindPlacements(values, &all); err != nil {
		return err
	}
	if err := page.bindPacks(product, r, &all); err != nil {
		return err
	}
	return all.Err()
}

func locationParams(r *http.Request) (url.Values, error) {
	if r.MultipartForm == nil {
		return r.PostForm, nil
	}
	// Every input in the location editor is scalar, including indexed rows.
	for key := range r.MultipartForm.File {
		if key == "product" || strings.HasPrefix(key, "product[") {
			return nil, params.ErrIndexed
		}
	}
	if r.MultipartForm.Value != nil {
		return r.MultipartForm.Value, nil
	}
	return r.PostForm, nil
}

func (page *locationPage) bindPlacements(values url.Values, issues *model.Errors[inventory.Product]) error {
	spec := params.Indexed{IssueName: "placements", Limit: len(page.Rows), Fields: []string{"original", "aisle", "id", "_destroy"}}
	rows, err := spec.Parse("product[placements_attributes]", values)
	if err != nil {
		return err
	}
	slots, err := params.MatchIndexed(rows, "original", page.Rows, func(row locationRow) string { return row.Original })
	if err != nil {
		return err
	}
	for i, slot := range slots {
		row := &page.Rows[i]
		if slot != nil {
			if err := row.match(slot.Values); err != nil {
				return err
			}
		}
		if !row.bind(slot.Scoped(row.Scope)) {
			issues.Import(slot.IssuePath(), row.Form.Issues...)
		}
	}
	return nil
}

func (row locationRow) match(fields url.Values) error {
	if !row.Existing {
		if fields.Has("id") || fields.Has("_destroy") {
			return params.ErrRowConflict
		}
		return nil
	}
	id, err := params.Scalar[int64](fields["id"])
	if err != nil || id < 1 {
		return params.ErrIndexed
	}
	if id != row.ID {
		return params.ErrRowConflict
	}
	return nil
}

func (row *locationRow) bind(values url.Values) bool {
	row.Added = values != nil && !row.Existing
	var request *http.Request
	if values != nil {
		request = &http.Request{PostForm: values}
	}
	original := placementEdit{Aisle: row.Aisle}
	var input placementEdit
	if row.Existing {
		row.Form, input = web.RecordForm[placementEdit, placementEdit](row.Scope)(web.FormTarget{}, original, request)
	} else {
		var added newPlacement
		row.Form, added = web.RecordForm[placementEdit, newPlacement](row.Scope)(web.FormTarget{}, original, request)
		input.Aisle = added.Aisle
	}
	aisle := strings.TrimSpace(input.Aisle)
	row.remove = input.Remove
	var issues model.Errors[placementEdit]
	if row.Existing && values != nil && !row.remove {
		issues.Require(model.Field[placementEdit, string]("aisle"), aisle, "Enter an aisle or select Remove.")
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
	children := inventory.Products.Placements.For(&product)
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
