package sqlite

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

// LabelSheet prints labels in the requested order. Repeat a product ID for
// additional copies. Mount on GET /labels inside the inventory application.
func LabelSheet(shop *sql.DB, labels cache.Store) http.Handler {
	return labelSheet(shop, labels, nil)
}

// EncryptedLabelSheet requires a dedicated cache namespace and application
// keys shared across requests. An unreadable label fails the entire sheet.
func EncryptedLabelSheet(shop *sql.DB, labels cache.Store, keys cache.Keyring) http.Handler {
	return labelSheet(shop, labels, &keys)
}

func labelSheet(shop *sql.DB, labels cache.Store, keys *cache.Keyring) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		raw := r.URL.Query()["id"]
		if len(raw) == 0 || len(raw) > 100 {
			http.Error(w, "Choose between 1 and 100 labels.", http.StatusBadRequest)
			return
		}
		order := make([]string, len(raw))
		requested := make([]record.Key[inventory.Product], len(raw))
		for i, s := range raw {
			id, err := strconv.ParseInt(s, 10, 64)
			if err != nil || id < 1 {
				http.Error(w, "Invalid product ID.", http.StatusBadRequest)
				return
			}
			order[i] = strconv.FormatInt(id, 10)
			requested[i] = inventory.Products.Key(id)
		}
		products, err := record.RelationOf(inventory.Products).FindMany(ctx, sqlite.Wrap(shop), requested...)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Unable to read products.", http.StatusInternalServerError)
			return
		}
		byID := make(map[string]inventory.Product, len(products))
		versions := make(map[string]string, len(products))
		for _, product := range products {
			key := strconv.FormatInt(product.ID, 10)
			byID[key] = product
			versions[key] = strconv.FormatInt(product.LockVersion, 10)
		}
		values := cache.Typed(labels, cache.Text[string]{}).Local()
		if keys != nil {
			values = values.Encrypted(*keys)
		}
		// Decode every hit before rendering any misses. A busy writer must
		// never mask an unreadable encrypted label elsewhere on the sheet.
		rendered, err := values.GetVersions(ctx, versions)
		if err != nil {
			http.Error(w, "Unable to load labels.", http.StatusInternalServerError)
			return
		}
		printer := labelPrinter{store: values}
		var page bytes.Buffer
		page.WriteString(`<!doctype html><meta charset="utf-8"><title>Inventory labels</title><ol>`)
		for _, key := range order {
			data, ok := rendered[key]
			if !ok {
				data, err = printer.print(ctx, byID[key])
				if err != nil {
					http.Error(w, "Unable to render labels.", http.StatusInternalServerError)
					return
				}
				rendered[key] = data
			}
			page.WriteString("<li>")
			page.WriteString(data)
			page.WriteString("</li>")
		}
		page.WriteString("</ol>")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if _, writeErr := page.WriteTo(w); writeErr != nil {
			report.Send(ctx, writeErr, report.Options{Source: "inventory.labels", Unhandled: true})
		}
	})
}
