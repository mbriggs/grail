package sqlite

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestLabelSheet(t *testing.T) {
	t.Parallel()
	t.Run("single", func(t *testing.T) { exerciseSheet(t, false) })
	t.Run("sharded", func(t *testing.T) { exerciseSheet(t, true) })
}

func exerciseSheet(t *testing.T, sharded bool) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "shop.db")
	shop, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, shop)
	labels, err := OpenLabels(ctx, filepath.Join(dir, "labels.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, labels.DB)
	var backend cache.Store = labels
	var east cache.SQLite
	if sharded {
		east, err = OpenLabels(ctx, filepath.Join(dir, "east.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, east.DB)
		backend, err = cache.NewSharded(map[string]cache.SQLite{"west": labels, "east": east})
		if err != nil {
			t.Fatal(err)
		}
	}
	input := inventory.ProductInput{Name: "<Tea>", InventoryCount: 2}
	tea, err := input.Create(ctx, sqlite.Wrap(shop))
	if err != nil {
		t.Fatal(err)
	}
	if _, createErr := (inventory.ProductInput{Name: "Coffee"}).Create(ctx, sqlite.Wrap(shop)); createErr != nil {
		t.Fatal(createErr)
	}
	// The printer reads the WAL while the shop edits products. Its cache
	// has a separate writer, even on a cold request.
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro"}
	reader, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, reader)
	p := inventory.Products
	item, err := p.Find(ctx, sqlite.Wrap(reader), tea.ID)
	if err != nil {
		t.Fatal(err)
	}
	item.Name = "Coffee"
	readOnly := func(err error) {
		t.Helper()
		var code interface{ Code() int }
		if !errors.As(err, &code) || code.Code()&0xff != sqlite3.SQLITE_READONLY {
			t.Fatalf("expected read-only database, got %v", err)
		}
	}
	_, err = p.Save(ctx, sqlite.Wrap(reader), item)
	readOnly(err)
	_, err = p.Destroy(ctx, sqlite.Wrap(reader), item.ID, item.LockVersion)
	readOnly(err)
	_, err = p.Where(p.ID.Eq(item.ID)).UpdateAll(ctx, sqlite.Wrap(reader), p.Name.Set(item.Name))
	readOnly(err)
	mux := http.NewServeMux()
	mux.Handle("GET /labels", LabelSheet(reader, backend))
	var generated, reads, batchHits int
	observed := cache.WithObserver(ctx, func(_ context.Context, event cache.Event) {
		switch {
		case event.Kind == cache.Generate:
			generated++
		case event.Kind == cache.ReadMulti:
			batchHits += event.Hits
		case event.Kind == cache.Read:
			reads++
		}
	})
	request := func(query string, want int) string {
		generated, reads, batchHits = 0, 0, 0
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(observed, "GET", "/labels?"+query, nil))
		if w.Code != want {
			t.Fatalf("%v: %d %s", query, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	request("id=1&id=99", 404)
	request("id=1&id=abc", 400)
	request(strings.Repeat("id=1&", 101), 400)
	const query = "id=1&id=2&id=1"
	first := request(query, 200)
	if generated != 2 || reads != 2 || batchHits != 0 {
		t.Fatal("cold sheet", generated, reads, batchHits)
	}
	if strings.Count(first, "&lt;Tea&gt;") != 2 || strings.Count(first, "Coffee") != 1 || strings.Index(first, "Coffee") < strings.Index(first, "&lt;Tea&gt;") || strings.LastIndex(first, "&lt;Tea&gt;") < strings.Index(first, "Coffee") {
		t.Fatal(first)
	}
	if sharded {
		// Solid Cache maps labels:v2:1 to west and labels:v2:2 to east.
		for key, db := range map[string]cache.SQLite{"1": labels, "2": east} {
			hits, getMultiErr := db.GetMulti(ctx, "1", "2")
			if getMultiErr != nil || len(hits) != 1 || hits[key] == nil {
				t.Fatal(key, hits, getMultiErr)
			}
		}
	}
	// A concurrent sweep has deleted labels but hasn't committed. A warm
	// request on a second connection can still use the committed WAL snapshot.
	labels.DB.SetMaxOpenConns(2)
	sweep, err := labels.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, sweep)
	if _, err := sweep.ExecContext(ctx, "DELETE FROM grail_cache_entries"); err != nil {
		t.Fatal(err)
	}
	if warm := request(query, 200); warm != first {
		t.Fatal(warm)
	}
	if generated != 0 || reads != 0 || batchHits != 2 {
		t.Fatal("warm sheet", generated, reads, batchHits)
	}
	if err := sweep.Rollback(); err != nil {
		t.Fatal(err)
	}
	input.InventoryCount = 7
	if _, err := input.Update(ctx, sqlite.Wrap(shop), tea); err != nil {
		t.Fatal(err)
	}
	if next := request(query, 200); strings.Count(next, "7 in stock") != 2 {
		t.Fatal(next)
	}
	if generated != 1 || reads != 1 || batchHits != 1 {
		t.Fatal("edited sheet", generated, reads, batchHits)
	}
}

func TestEncryptedLabelRotation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	shop, err := Open(ctx, filepath.Join(dir, "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, shop)
	labels, err := OpenLabels(ctx, filepath.Join(dir, "private.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, labels.DB)
	labels.Namespace = "private-labels:v1"
	input := inventory.ProductInput{Name: "Private inventory", InventoryCount: 2}
	product, err := input.Create(ctx, sqlite.Wrap(shop))
	if err != nil {
		t.Fatal(err)
	}
	old, next := make([]byte, 32), make([]byte, 32)
	rand.Read(old)
	rand.Read(next)
	query := "/labels?id=1&id=1"
	request := func(status int, keys ...[]byte) string {
		t.Helper()
		ring, newKeyringErr := cache.NewKeyring(keys...)
		if newKeyringErr != nil {
			t.Fatal(newKeyringErr)
		}
		w := httptest.NewRecorder()
		EncryptedLabelSheet(shop, labels, ring).ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", query, nil))
		if w.Code != status {
			t.Fatalf("expected %d, got %d", status, w.Code)
		}
		return w.Body.String()
	}
	first := request(200, old)
	if strings.Count(first, input.Name) != 2 {
		t.Fatal(first)
	}
	data, hit, err := labels.Get(ctx, "1")
	if err != nil || !hit || bytes.Contains(data, []byte(input.Name)) {
		t.Fatal(hit, err)
	}
	if failed := request(500, next); strings.Contains(failed, input.Name) {
		t.Fatal("leaked partial sheet")
	}
	if rotated := request(200, old, next); rotated != first {
		t.Fatal(rotated)
	}
	input.InventoryCount = 4
	if _, err := input.Update(ctx, sqlite.Wrap(shop), product); err != nil {
		t.Fatal(err)
	}
	updated := request(200, old, next)
	if !strings.Contains(updated, "4 in stock") || updated != request(200, next) {
		t.Fatal(updated)
	}
	request(500, old)

	// A miss before an unreadable hit must not publish under the wrong key.
	if _, err := (inventory.ProductInput{Name: "Second"}).Create(ctx, sqlite.Wrap(shop)); err != nil {
		t.Fatal(err)
	}
	query = "/labels?id=2&id=1"
	if failed := request(500, old); strings.Contains(failed, "Second") {
		t.Fatal("partial response")
	}
	if _, hit, err := labels.Get(ctx, "2"); err != nil || hit {
		t.Fatal("wrote during failed rotation", hit, err)
	}
	if ok := request(200, next); !strings.Contains(ok, "Second") {
		t.Fatal(ok)
	}
}

func TestLabelSheetFailures(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	shop, err := Open(ctx, filepath.Join(dir, "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, shop)
	labels, err := OpenLabels(ctx, filepath.Join(dir, "labels.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, labels.DB)
	for _, name := range []string{"Tea", "Coffee"} {
		if _, createErr := (inventory.ProductInput{Name: name}).Create(ctx, sqlite.Wrap(shop)); createErr != nil {
			t.Fatal(createErr)
		}
	}
	printSheet := func(query string, status int, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		LabelSheet(shop, labels).ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/labels?"+query, nil))
		if w.Code != status || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s returned %d %q", query, w.Code, w.Body.String())
		}
		if status == 500 && strings.TrimSpace(w.Body.String()) != want {
			t.Fatalf("printed a partial sheet or private error: %s", w.Body)
		}
	}
	// A cached first label must never reach the response if a later write fails.
	printSheet("id=1", 200, "Tea")
	if _, execErr := labels.DB.ExecContext(ctx, "CREATE TRIGGER reject_label BEFORE INSERT ON grail_cache_entries BEGIN SELECT RAISE(ABORT, 'private detail'); END"); execErr != nil {
		t.Fatal(execErr)
	}
	printSheet("id=1&id=2", 500, "Unable to render labels.")
	if _, execErr := labels.DB.ExecContext(ctx, "DROP TRIGGER reject_label"); execErr != nil {
		t.Fatal(execErr)
	}
	printSheet("id=1&id=2", 200, "Coffee")
	// Warm cache entries cannot substitute for the current product versions.
	if _, execErr := shop.ExecContext(ctx, "ALTER TABLE products RENAME TO unavailable"); execErr != nil {
		t.Fatal(execErr)
	}
	printSheet("id=1&id=2", 500, "Unable to read products.")
}

func TestBusyLabelSheet(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	shop, err := Open(ctx, filepath.Join(dir, "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, shop)
	for _, name := range []string{"Tea & biscuits", "Coffee"} {
		if _, createErr := (inventory.ProductInput{Name: name}).Create(ctx, sqlite.Wrap(shop)); createErr != nil {
			t.Fatal(createErr)
		}
	}
	path := filepath.Join(dir, "labels.db")
	labels, err := OpenLabels(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, labels.DB)
	writer, err := OpenLabels(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, writer.DB)
	if _, execErr := labels.DB.ExecContext(ctx, "PRAGMA busy_timeout=0"); execErr != nil {
		t.Fatal(execErr)
	}
	tx, err := writer.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	var warnings, reads int
	ctx = report.WithSubscriber(ctx, "labels", func(_ context.Context, e report.Event) {
		if e.Source != "inventory.labels" || !e.Handled {
			t.Error(e)
		}
		warnings++
	})
	ctx = cache.WithObserver(ctx, func(_ context.Context, e cache.Event) {
		if e.Kind == cache.Read && e.During == cache.Fetch {
			reads++
		}
	})
	request := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, "GET", "/labels?"+strings.Repeat("id=01&id=2&", 50), nil)
		LabelSheet(shop, labels).ServeHTTP(w, req)
		if w.Code != 200 || strings.Count(w.Body.String(), "Tea &amp; biscuits") != 50 || strings.Count(w.Body.String(), "Coffee") != 50 {
			t.Fatal(w.Code, w.Body)
		}
		return w.Body.String()
	}
	first := request()
	if warnings != 1 || reads != 1 {
		t.Fatalf("one busy writer caused %d warnings and %d fetch reads", warnings, reads)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	reads = 0
	if request() != first || reads != 2 || warnings != 1 {
		t.Fatal("recovery", reads, warnings)
	}
	reads = 0
	if request() != first || reads != 0 || warnings != 1 {
		t.Fatal("warm", reads, warnings)
	}
}
