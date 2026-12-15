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
)

// LabelSheet prints labels in the requested order. Repeat a product ID for
// additional copies. Mount on GET /labels inside the inventory application.
func LabelSheet(shop *sql.DB, labels LabelCache) http.Handler {
	return labelSheet(shop, labels, nil)
}

// EncryptedLabelSheet requires a dedicated cache namespace and application
// keys shared across requests. An unreadable label fails the entire sheet.
func EncryptedLabelSheet(shop *sql.DB, labels LabelCache, keys cache.Keyring) http.Handler {
	return labelSheet(shop, labels, &keys)
}

func labelSheet(shop *sql.DB, labels LabelCache, keys *cache.Keyring) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		raw := r.URL.Query()["id"]
		if len(raw) == 0 || len(raw) > 100 {
			http.Error(w, "Choose between 1 and 100 labels.", http.StatusBadRequest)
			return
		}
		ids := make([]int64, len(raw))
		requested := make([]record.Key[inventory.Product], len(raw))
		for i, s := range raw {
			id, err := strconv.ParseInt(s, 10, 64)
			if err != nil || id < 1 {
				http.Error(w, "Invalid product ID.", http.StatusBadRequest)
				return
			}
			ids[i] = id
			requested[i] = inventory.Products.Key(id)
		}
		products, err := inventory.Products.FindMany(ctx, shop, requested...)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Unable to read products.", http.StatusInternalServerError)
			return
		}
		byID := make(map[int64]inventory.Product, len(products))
		versions := make(map[string]string, len(products))
		for _, product := range products {
			byID[product.ID] = product
			versions[strconv.FormatInt(product.ID, 10)] = strconv.FormatInt(product.LockVersion, 10)
		}
		// Warm the request once. Repeated products share hits and newly rendered
		// labels, while each render still checks the product's revision.
		local := labels.Local()
		if _, err := local.GetVersions(ctx, versions); err != nil {
			http.Error(w, "Unable to load labels.", http.StatusInternalServerError)
			return
		}
		values := cache.Typed(local, cache.Text[string]{})
		if keys != nil {
			values = values.Encrypted(*keys)
		}
		var page bytes.Buffer
		page.WriteString(`<!doctype html><meta charset="utf-8"><title>Inventory labels</title><ol>`)
		for _, id := range ids {
			data, err := productLabel(ctx, values, byID[id])
			if err != nil {
				http.Error(w, "Unable to render labels.", http.StatusInternalServerError)
				return
			}
			page.WriteString("<li>")
			page.Write(data)
			page.WriteString("</li>")
		}
		page.WriteString("</ol>")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		page.WriteTo(w)
	})
}
