package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestProductIndexCounts(t *testing.T) {
	t.Parallel()
	db := storeDB(t)
	probe := &finderProbe{DB: db}
	handler := web.Routes(pg.Wrap(probe))
	index := func(search string, units, empty int, rows ...string) {
		t.Helper()
		probe.calls = 0
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/products"+search, nil))
		body := w.Body.String()
		if w.Code != http.StatusOK ||
			!strings.Contains(body, fmt.Sprintf("Total units</dt><dd>%d</dd>", units)) ||
			!strings.Contains(body, fmt.Sprintf("Out of stock</dt><dd>%d</dd>", empty)) {
			t.Fatal(body)
		}
		items := strings.Split(body, "<tr>")
		if len(rows) == 0 {
			if !strings.Contains(body, `class="empty"`) || len(items) != 1 {
				t.Fatal(body)
			}
		} else if len(items) != len(rows)+2 {
			t.Fatal(body)
		}
		for i, row := range rows {
			if !strings.Contains(items[i+2], row+"</td>") {
				t.Fatalf("want %q in row %d: %s", row, i, items[i+2])
			}
		}
		if probe.calls != 1 {
			t.Errorf("index with %d results made %d queries", len(rows), probe.calls)
		}
	}
	index("", 0, 0)
	_, err := db.Exec(t.Context(), `INSERT INTO products(name,inventory_count,created_at,updated_at)
 VALUES ('Zulu',0,now(),now()),('A%_',2,now(),now()),('A%_',3,now(),now()),('Axx',4,now(),now());
 INSERT INTO subscribers(product_id,email,created_at) VALUES (1,'a',now()),(3,'a',now()),(3,'b',now())`)
	check(t, err)
	const first = `href="/products/2">A%_</a>`
	const second = `href="/products/3">A%_</a><small class="watchers">2 subscribed</small>`
	index("", 9, 1, first, second, `href="/products/4">Axx</a>`, `href="/products/1">Zulu</a><small class="watchers">1 subscribed</small>`)
	index("?q=+a%25_+", 5, 0, first, second)
	index("?q=zulu", 0, 1, `href="/products/1">Zulu</a><small class="watchers">1 subscribed</small>`)
	index("?q=missing", 0, 0)
}

func BenchmarkProductIndex(b *testing.B) {
	db := testdb.Postgres(b, os.DirFS("db/migrate"))
	probe := &finderProbe{DB: db}
	handler := web.Routes(pg.Wrap(probe))
	_, err := db.Exec(b.Context(), `INSERT INTO products(name,created_at,updated_at)
 SELECT 'Item '||i,now(),now() FROM generate_series(1,100) i`)
	if err != nil {
		b.Fatal(err)
	}
	for _, n := range []int{0, 10000} {
		_, err := db.Exec(b.Context(), `INSERT INTO subscribers(product_id,email,created_at)
 SELECT 1+i%100,i::text,now() FROM generate_series(1,$1::int) i`, n)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := db.Exec(b.Context(), "ANALYZE products; ANALYZE subscribers"); err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("%d-subscribers", n), func(b *testing.B) {
			probe.calls = 0
			b.ReportAllocs()
			var w *httptest.ResponseRecorder
			for b.Loop() {
				w = httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/products", nil))
			}
			if w.Code != http.StatusOK || bytes.Count(w.Body.Bytes(), []byte("100 subscribed")) != n/100 {
				b.Fatal("incorrect product counts")
			}
			b.ReportMetric(float64(probe.calls)/float64(b.N), "queries/op")
		})
	}
}

func BenchmarkProductShow(b *testing.B) {
	db := testdb.Postgres(b, os.DirFS("db/migrate"))
	if _, err := db.Exec(b.Context(), `INSERT INTO products(name,inventory_count,created_at,updated_at)
 VALUES ('Tea & coffee',0,now(),now())`); err != nil {
		b.Fatal(err)
	}
	probe := &finderProbe{DB: db}
	handler := web.Routes(pg.Wrap(probe))
	b.ReportAllocs()
	var w *httptest.ResponseRecorder
	for b.Loop() {
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/products/1", nil))
	}
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Tea &amp; coffee") || probe.calls != b.N {
		b.Fatal(w.Code, probe.calls, b.N)
	}
	b.ReportMetric(float64(probe.calls)/float64(b.N), "queries/op")
}
