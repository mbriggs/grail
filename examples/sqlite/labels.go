package sqlite

import (
	"context"
	"html/template"
	"strconv"
	"strings"
	"time"

	"grail/cache"
	"grail/examples/sqlite/inventory"
)

// OpenLabels uses a separate file for disposable rendered labels.
// Close the returned store's DB when the application stops.
func OpenLabels(ctx context.Context, path string) (cache.SQLite, error) {
	db, err := openFile(ctx, path, cache.SQLiteMigrations())
	if err != nil {
		return cache.SQLite{}, err
	}
	return cache.SQLite{DB: db, Namespace: "labels:v2"}, nil
}

// LabelCache supplies a fresh view for one request, whether labels live in
// one SQLite file or several.
type LabelCache interface {
	Local() cache.Local
}

var label = template.Must(template.New("label").Parse(`<strong>{{.Name}}</strong> ({{.InventoryCount}} in stock)`))

// ProductLabel renders a committed product snapshot. The namespace tracks
// template changes and the lock version tracks changes to product data.
func ProductLabel(ctx context.Context, store LabelCache, product inventory.Product) ([]byte, error) {
	return productLabel(ctx, cache.Typed(store.Local(), cache.Text[string]{}), product)
}

func productLabel(ctx context.Context, store cache.Values[string], product inventory.Product) ([]byte, error) {
	key := strconv.FormatInt(product.ID, 10)
	revision := strconv.FormatInt(product.LockVersion, 10)
	html, err := store.WithVersion(revision).Fetch(ctx, key, cache.FetchOptions{TTL: time.Hour}, func(context.Context) (string, error) {
		var buf strings.Builder
		if err := label.Execute(&buf, product); err != nil {
			return "", err
		}
		return buf.String(), nil
	})
	if err != nil {
		return nil, err
	}
	return []byte(html), nil
}
