//go:build editloop

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
)

// Opt in because this creates and repeatedly compiles external shops on both engines.
// Use a disposable PostgreSQL database through the normal testdb fixture.
func TestShopEditLoop(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) { exerciseShopLoop(t, engine) })
	}
}

func exerciseShopLoop(t *testing.T, engine string) {
	root, rootErr := filepath.Abs("../..")
	if rootErr != nil {
		t.Fatal(rootErr)
	}
	app := cli{dir: filepath.Join(t.TempDir(), "shop"), env: map[string]string{"GOWORK": "off", "GRAIL_ROOT": root, "GRAIL_ENV": "development", "DATABASE_URL": "", "GRAIL_SQLITE_PATH": ""}}
	args := []string{"new", "--source", root, "--module", "example.org/shop"}
	input := "domain/product/input.go"
	kind, controller := "Input", "web/controllers/products/products_controller.go"
	number := "int32"
	if engine == "sqlite" {
		app.env["GRAIL_SQLITE_PATH"] = "db/development.sqlite3"
		args = append(args, "--sqlite")
		number = "int64"
	} else {
		dsn := testdb.Postgres(t).Config().ConnString()
		app.env["DATABASE_URL"] = dsn
		app.env["GRAIL_APP_TEST_URL"] = dsn
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	if err := run(ctx, append(args, app.dir)); err != nil {
		t.Fatal(err)
	}
	runShop := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "./bin/grail", args...) //nolint:gosec // All shop commands are literal test cases.
		cmd.Dir, cmd.Env = app.dir, app.environ()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	runShop("g", "scaffold", "Product", "name:string")
	runShop("db:prepare")
	t.Logf("generated and migrated in %s", time.Since(start))
	if _, err := migrate.Create(app.path("db/migrate"), "add_stock_to_products",
		"ALTER TABLE products ADD COLUMN stock integer NOT NULL DEFAULT 0;",
		"ALTER TABLE products DROP COLUMN stock;"); err != nil {
		t.Fatal(err)
	}
	files, err := os.OpenRoot(app.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := files.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	edit := func(name string, pairs ...string) {
		t.Helper()
		data, err := files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		src := string(data)
		for i := 0; i < len(pairs); i += 2 {
			if !strings.Contains(src, pairs[i]) {
				t.Fatalf("%s missing %q", name, pairs[i])
			}
			src = strings.Replace(src, pairs[i], pairs[i+1], 1)
		}
		if err := files.WriteFile(name, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	edit(input, "type "+kind+" struct {", "type "+kind+" struct {\n Stock "+number+" `form:\"stock\" label:\"Stock\"`",
		"row.Name = in.Name", "row.Stock = in.Stock\n row.Name = in.Name")
	edit("web/views/products/show.html.grail", "</dl>", "<dt>Stock</dt><dd>{{ data.Stock }}</dd></dl>")
	runShop("db:prepare")
	test := testcases.GoCommand(ctx, "test", "-count=1", "./web")
	test.Dir, test.Env = app.dir, app.environ()
	if out, err := test.CombinedOutput(); err != nil {
		t.Fatalf("extended resource: %v\n%s", err, out)
	}
	t.Logf("extended and tested in %s", time.Since(start))
	if err := files.WriteFile("web/views/layouts/products.html.grail", []byte("<main>Product layout <p>{{ view.Notice }}</p>{{ data }}</main>"), 0600); err != nil {
		t.Fatal(err)
	}
	exerciseLiveShop(t, ctx, app, files, controller)
	t.Logf("completed edit and recovery in %s", time.Since(start))
	runShop("g", "scaffold", "Review", "product:references", "body:text", "lock_version:integer")
	runShop("g", "scaffold", "Offer", "sku:uuid:uniq", "amount:decimal:uniq", "lock_version:integer")
	runShop("g", "authentication")
	runShop("db:prepare")
	runShop("db:generate", "--check")
	runShop("lint")
	for _, cmd := range []*exec.Cmd{testcases.GoCommand(ctx, "mod", "tidy", "-diff"), testcases.GoCommand(ctx, "test", "-count=1", "./...")} {
		cmd.Dir, cmd.Env = app.dir, app.environ()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generated shop: %v\n%s", err, out)
		}
	}
	t.Logf("tested references, unique decimal and UUID, and authentication in %s", time.Since(start))
}

func exerciseLiveShop(t *testing.T, ctx context.Context, app cli, files *os.Root, file string) {
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err = listener.Close(); err != nil {
		t.Fatal(err)
	}
	app.env["GRAIL_ADDR"] = addr
	const logPath = "server.log"
	log, err := files.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := log.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	const view = "web/views/products/index.html.grail"
	original, err := files.ReadFile(view)
	if err != nil {
		t.Fatal(err)
	}
	if err = files.WriteFile(view, []byte("{{ data.BrokenAtBoot }}"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "./bin/grail", "server")
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = app.dir, app.environ(), log, log
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Signal(os.Interrupt)
		if waitErr := cmd.Wait(); waitErr != nil {
			t.Error(waitErr)
		}
	}()
	write := func(file, src string) {
		t.Helper()
		if writeErr := files.WriteFile(file, []byte(src), 0600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	client := http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	waitFor := func(status int, marker, diagnostic string) {
		t.Helper()
		deadline := time.Now().Add(time.Minute)
		var last string
		for ctx.Err() == nil && time.Now().Before(deadline) {
			req, requestErr := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/products", nil)
			if requestErr != nil {
				t.Fatal(requestErr)
			}
			if resp, responseErr := client.Do(req); responseErr == nil {
				data, readErr := io.ReadAll(resp.Body)
				if closeErr := resp.Body.Close(); closeErr != nil {
					t.Error(closeErr)
				}
				last = string(data)
				if readErr == nil && resp.StatusCode == status && strings.Contains(last, marker) {
					if diagnostic == "" {
						return
					}
					output, _ := files.ReadFile(logPath)
					if strings.Contains(string(output), diagnostic) {
						return
					}
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		output, _ := files.ReadFile(logPath)
		t.Fatalf("missing %q / %q, response %s\n%s", marker, diagnostic, last, output)
	}
	expect := func(marker, diagnostic string) {
		t.Helper()
		waitFor(http.StatusOK, marker, diagnostic)
	}
	waitFor(http.StatusServiceUnavailable, "template error", "BrokenAtBoot")
	write(view, string(original))
	expect("No records here", "")
	expect("Product layout", "")
	write(view, "<p>live template</p>")
	expect("live template", "")
	write(view, "{{ data.MissingField }}")
	waitFor(http.StatusServiceUnavailable, "template error", "MissingField")
	write(view, "<p>{{ view.Heading }}</p>")
	expect("Products", "")
	const query = "domain/queries.sql"
	sql := func(expr string) string {
		return fmt.Sprintf("-- name: StockHeading :one\n-- result: heading string\nSELECT %s AS heading FROM products;", expr)
	}
	write(query, sql("missing_stock_field"))
	waitFor(http.StatusServiceUnavailable, "missing_stock_field", "missing_stock_field")
	write(query, sql("coalesce(max(name), 'Checked stock')"))
	src, err := files.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(src), "return domain.Products.Order", "title, err := domain.StockHeading(ctx,c.DB)\n if err != nil { return record.RowPage[domain.Product]{}, err }\n c.Heading=title\n return domain.Products.Order", 1)
	write(file, changed)
	expect("Checked stock", "")
	write(query, sql("coalesce(max(name), 'Fresh stock')"))
	expect("Fresh stock", "")
	const topic = "domain/stock.queries.sql"
	write(topic, "-- name: Other :one\nSELECT missing_topic_field FROM products;")
	waitFor(http.StatusServiceUnavailable, "missing_topic_field", "stock.queries.sql")
	write(topic, "-- name: Other :one\n-- result: n int64\nSELECT count(*) AS n FROM products;")
	expect("Fresh stock", "")
	write(file, changed+"\nvar _ = missingStockValue\n")
	waitFor(http.StatusServiceUnavailable, "missingStockValue", "missingStockValue")
	write(file, strings.Replace(changed, "c.Heading=title", "c.Heading=title+\" repaired\"", 1))
	expect("Fresh stock repaired", "")
}
