package main

import (
	"bytes"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

const shopTables = `
CREATE TABLE customers(tenant_id bigint NOT NULL, id bigint NOT NULL, name text NOT NULL, PRIMARY KEY(tenant_id,id));
CREATE TABLE products(tenant_id bigint NOT NULL, sku citext NOT NULL, title text NOT NULL, listed bigint NOT NULL, PRIMARY KEY(tenant_id,sku));
CREATE TABLE orders(tenant_id bigint NOT NULL, id bigint NOT NULL, customer_id bigint NOT NULL, note text,
 PRIMARY KEY(tenant_id,id), FOREIGN KEY(tenant_id,customer_id) REFERENCES customers(tenant_id,id));
CREATE TABLE order_lines(tenant_id bigint NOT NULL, order_id bigint NOT NULL, line_no bigint NOT NULL, sku citext NOT NULL,
 PRIMARY KEY(tenant_id,order_id,line_no), FOREIGN KEY(tenant_id,order_id) REFERENCES orders(tenant_id,id),
 FOREIGN KEY(tenant_id,sku) REFERENCES products(tenant_id,sku));
INSERT INTO customers VALUES(1,1,'Ada'),(2,1,'Bea'),(2,2,'Cam');
INSERT INTO products VALUES(1,'Tea','Assam',1),(2,'Tea','Ceylon',1),(1,'Mint','Private',0);
INSERT INTO orders VALUES(1,7,1,NULL),(1,8,1,'gift'),(2,7,1,'secret');
INSERT INTO order_lines VALUES(1,7,2,'Tea'),(1,7,1,'tea'),(1,8,1,'mint'),(2,7,1,'Tea');
`
const summarySQL = `CREATE VIEW order_summaries AS
 SELECT l.tenant_id,l.order_id,l.line_no,c.name AS buyer,p.title
 FROM order_lines l
 JOIN orders o ON o.tenant_id=l.tenant_id AND o.id=l.order_id
 JOIN customers c ON c.tenant_id=o.tenant_id AND c.id=o.customer_id
 LEFT JOIN products p ON p.tenant_id=l.tenant_id AND p.sku=l.sku AND p.listed=1;`

const notesSQL = "CREATE VIEW order_notes AS SELECT tenant_id,id,note FROM orders;"

func TestRailsConnectedShop(t *testing.T) {
	runRailsConnected(t, "CREATE EXTENSION citext;"+shopTables+summarySQL+notesSQL, "shop.rb")
}

func TestConnectedShop(t *testing.T) {
	t.Parallel()
	for _, engine := range []string{"postgres", "sqlite"} {
		t.Run(engine, func(t *testing.T) { t.Parallel(); connectedShop(t, engine == "sqlite") })
	}
}

func connectedShop(t *testing.T, lite bool) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := filepath.Abs("../..")
	must(err)
	app := cli{dir: t.TempDir(), env: map[string]string{"DATABASE_URL": "", "GRAIL_SQLITE_PATH": "", "GOWORK": "off"}}
	writeTestModule(t, app.dir, "example.com/shop", root)
	write := func(path, src string) { t.Helper(); must(os.WriteFile(app.path(path), []byte(src), 0600)) }
	write("grail.json", `{"records":[{"package":"accounts","output":"accounts/records.gen.go","tables":["customers"]},
 {"package":"catalog","output":"catalog/records.gen.go","tables":["products"]},
 {"package":"fulfillment","associations":true,"output":"fulfillment/records.gen.go"}]}`)
	dir := app.path("db/migrate")
	must(os.MkdirAll(dir, 0700))
	runner := migrate.Runner{Sources: []fs.FS{os.DirFS(dir)}, Environment: "test"}
	tables := "CREATE EXTENSION citext;" + shopTables
	views := summarySQL + notesSQL
	down := "DROP VIEW order_notes; DROP VIEW order_summaries;"
	if lite {
		runner.SQLitePath = app.path("shop.db")
		app.env["GRAIL_SQLITE_PATH"] = runner.SQLitePath
		tables = strings.ReplaceAll(strings.Replace(shopTables, "citext", "text COLLATE NOCASE", 1), "citext", "text")
	} else {
		db := testdb.Postgres(t)
		runner.Connect = migratepg.Connect
		runner.URL = db.Config().ConnString()
		app.env["DATABASE_URL"] = runner.URL
		views += "CREATE MATERIALIZED VIEW daily_orders AS SELECT * FROM order_summaries;"
		down = "DROP MATERIALIZED VIEW daily_orders;" + down
	}
	write("db/migrate/001_shop.sql", tables)
	write("db/migrate/002_summary.sql", views+"\n---- create above / drop below ----\n"+down)
	must(runner.Migrate(ctx))
	generate := func(args ...string) error { return app.run(ctx, append([]string{"db:generate"}, args...)) }
	must(generate())
	must(generate("--check"))
	for _, pkg := range []string{"accounts", "catalog", "fulfillment"} {
		data, readFileErr := os.ReadFile(app.path(pkg + "/records.gen.go"))
		must(readFileErr)
		if bytes.Contains(data, []byte("example.com/shop/")) {
			t.Fatalf("import across domains in %s", pkg)
		}
	}
	fixture, err := template.ParseFiles("testdata/connected/shop.tmpl")
	must(err)
	var buf bytes.Buffer
	must(fixture.Execute(&buf, lite))
	src, err := format.Source(buf.Bytes())
	must(err)
	write("shop_test.go", string(src))
	run := func() ([]byte, error) {
		args := []string{"test", "-trimpath", "-count=1", "-v", "-gcflags=example.com/shop/...=-N -l -dwarf=false", "-ldflags=-s -w"}
		if raceEnabled {
			args = append(args, "-race")
		}
		cmd := testcases.GoCommand(ctx, append(args, ".")...)
		cmd.Dir, cmd.Env = app.dir, app.environ()
		return cmd.CombinedOutput()
	}
	out, err := run()
	if err != nil || !bytes.Contains(out, []byte("--- PASS: TestShop ")) || bytes.Contains(out, []byte("--- SKIP:")) {
		t.Fatalf("%v\n%s", err, out)
	}
	write("forbidden.go", "package shop\nimport f \"example.com/shop/fulfillment\"\nvar _=f.OrderNotes.Create\nvar _=f.OrderSummaries.Save\nvar _=f.Orders.Customer\n")
	out, err = run()
	for _, want := range []string{"OrderNotes.Create undefined", "OrderSummaries.Save undefined", "Orders.Customer undefined"} {
		if err == nil || !bytes.Contains(out, []byte(want)) {
			t.Fatalf("missing %q: %v\n%s", want, err, out)
		}
	}
	must(runner.To(ctx, 1))
	if generate("--check") == nil {
		t.Fatal("view removal undetected")
	}
	must(runner.Migrate(ctx))
	must(generate("--check"))

	// A changed predicate can change visibility without changing Go types.
	snapshot := app.path("db/schema.sql")
	must(runner.Dump(ctx, snapshot))
	before, err := readSource(app.dir, "db/schema.sql")
	must(err)
	if bytes.Contains(before, []byte("314159")) {
		t.Fatal("unexpected predicate before migration")
	}
	replace := func(view string) string {
		return down + "\n" + view + "\n---- create above / drop below ----\n" + down + "\n" + views
	}
	write("db/migrate/003_visibility.sql", replace(strings.Replace(views, "p.listed=1", "p.listed=314159", 1)))
	must(runner.Migrate(ctx))
	must(generate("--check"))
	must(runner.Dump(ctx, snapshot))
	definition, err := readSource(app.dir, "db/schema.sql")
	must(err)
	if !bytes.Contains(definition, []byte("314159")) {
		t.Fatal("snapshot ignored a changed view predicate")
	}
	must(runner.To(ctx, 2))
	write("db/migrate/004_projection.sql", replace(strings.Replace(views, "p.title", "p.title AS description", 1)))
	must(runner.Up(ctx, 4))
	if generate("--check") == nil {
		t.Fatal("changed projection undetected")
	}
	must(runner.To(ctx, 2))
	must(generate("--check"))
}
