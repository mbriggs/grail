package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
)

const preferenceTrace = `[null,false,null,[null,true],false,false,true,{"gift":null},false,false,false,[false,true],false,[false,true],false,{"future":{"id":9007199254740993},"gift":true},[null,false],false]`

func TestRailsOrderPreferences(t *testing.T) {
	out := railsShop(t, "preferences.rb")
	if strings.TrimSpace(string(out)) != preferenceTrace {
		t.Fatalf("Rails order preferences: %s", out)
	}
}

const orderStateTrace = `["packed","postal",10,"P",30,"C",90,"X",["A"],["B","C2"],["B"],["C2"]]`

func TestRailsOrderStates(t *testing.T) {
	out := railsShop(t, "order_states.rb")
	if strings.TrimSpace(string(out)) != orderStateTrace {
		t.Fatalf("Rails order states: %s", out)
	}
}

const emailIdentityTrace = `["ada@example.org",true,false,"ada+edit@example.org","Legacy@Example.ORG",false]`

func TestRailsEmailIdentity(t *testing.T) {
	out := railsShop(t, "email.rb")
	if strings.TrimSpace(string(out)) != emailIdentityTrace {
		t.Fatalf("Rails email normalization: %s", out)
	}
}

const resetPolicyTrace = "issued=yes,session=yes,other-purpose=no,other-lifetime=no,expired=no,changed-email=no,restored-email=yes,rollback=yes,changed-password=no"

func TestRailsResetPolicy(t *testing.T) {
	out := railsShop(t, "reset_policy.rb")
	if strings.TrimSpace(string(out)) != resetPolicyTrace {
		t.Fatalf("Rails reset policy: %s", out)
	}
}

func TestRailsSubmittedVersion(t *testing.T) {
	railsShop(t, "locking.rb")
}

func TestRailsRequiredParent(t *testing.T) {
	railsShop(t, "review.rb")
}

func railsShop(t *testing.T, script string) []byte {
	t.Helper()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	db := testdb.Postgres(t)
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/"+script)
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return out
}

func TestScaffoldReferenceFields(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"lock_version:integer"}, {"name", "lock_version:string"}, {"name", "lock_version:integer", "lock_version:integer"}, {""}, {"name:string:uniq:extra"}, {"code:string:"}} {
		var r resource
		if err := r.bindFields(args, packages{}); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	cfg := packages{owners: map[string]int{"": 0}, Records: []recordPackage{{Output: "domain/records.gen.go"}}}
	for _, field := range []string{"product:references:uniq", "product:belongs_to:uniq"} {
		var r resource
		if err := r.bindFields([]string{field}, cfg); err != nil {
			t.Fatal(err)
		}
		if len(r.Unique) != 1 || len(r.References) != 1 || r.Unique[0] != r.References[0] || r.Unique[0].Column != "product_id" {
			t.Fatalf("%s: unique and reference fields disagree: %+v", field, r)
		}
		for _, dialect := range []ddl{postgresDDL, sqliteDDL} {
			col, _, index, err := dialect.columnType(field, true)
			if err != nil || col != r.Unique[0].Column || index != "uniq" {
				t.Fatal(field, col, index, err)
			}
		}
	}
}

func TestScaffoldParents(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
	if err := os.WriteFile(app.path("go.mod"), []byte("module example.com/shop\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(want string, args ...string) {
		t.Helper()
		err := app.run(t.Context(), append([]string{"g"}, args...))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("%v: got %v, want %q", args, err, want)
		}
	}
	requests := func(table string) string {
		t.Helper()
		src, err := os.ReadFile(app.path("web/" + table + "_test.go"))
		if err != nil {
			t.Fatal(err)
		}
		return string(src)
	}
	run("product_id refers to products, but no migration creates that table", "scaffold", "Review", "product:references", "body:text")
	run("reviews cannot require a parent of its own kind", "scaffold", "Review", "review:references", "body:text")
	if _, err := os.Stat(app.path("db/migrate")); !os.IsNotExist(err) {
		t.Fatal("rejected scaffold wrote a migration", err)
	}
	// A model has no New page, so the application says how to create one.
	run("", "model", "Product", "name:string")
	run("", "scaffold", "Review", "product:references", "body:text")
	const blank = `t.Fatal("create a record for product_id here and return its ID")`
	if src := requests("reviews"); !strings.Contains(src, blank) || !strings.Contains(src, "func exampleReview(") {
		t.Fatal(src)
	}
	generated := func(table string) string {
		t.Helper()
		src, err := os.ReadFile(app.path("web/controllers/" + table + "/" + table + "_controller.go"))
		if err != nil {
			t.Fatal(err)
		}
		return string(src)
	}
	// A model's columns may be null, and a missing name is no use in a list.
	if src := generated("reviews"); strings.Contains(src, "editor") {
		t.Fatal(src)
	}
	run("", "scaffold", "Shelf", "body:text", "title:string")
	run("", "scaffold", "Box", "shelf:references", "note:string")
	if src := generated("boxes"); !strings.Contains(src, "domain.Shelves.Order(domain.Shelves.Title.Asc(), domain.Shelves.ID.Asc())") {
		t.Fatal("no list of shelf titles", src)
	}
	// A list must not show every account, or a column that may be long.
	run("", "scaffold", "Account", "name:string", "password_digest:string")
	run("", "scaffold", "Login", "account:references", "review:references", "note:string")
	if src := generated("logins"); strings.Contains(src, "editor") || strings.Contains(src, "Accounts") {
		t.Fatal(src)
	}
	run("", "scaffold", "Reply", "review:references", "product:references")
	if src := requests("replies"); strings.Contains(src, "t.Fatal(\"create a record") || !strings.Contains(src, "exampleReview(t, db, client)") {
		t.Fatal(src)
	}

	// An earlier layout prints no notice, so its generated tests cannot look for one.
	const layout = "web/views/layouts/application.html.grail"
	if src := requests("replies"); !strings.Contains(src, `"Reply saved."`) {
		t.Fatal(src)
	}
	markup, err := os.ReadFile(app.path(layout))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(app.path(layout), []byte("<main>{{ data }}</main>"), 0600); err != nil { //nolint:gosec // A temporary application.
		t.Fatal(err)
	}
	run("", "scaffold", "Label", "name:string")
	if src := requests("labels"); strings.Contains(src, "saved.") {
		t.Fatal(src)
	}
	if err = os.WriteFile(app.path(layout), markup, 0600); err != nil { //nolint:gosec // A temporary application.
		t.Fatal(err)
	}

	// A retry after a partial failure must produce the same file, even though
	// that file already holds a placeholder.
	before := requests("reviews")
	helpers, err := app.exampleHelpers("reviews_test.go")
	if err != nil || helpers["exampleProduct"] || !helpers["exampleReply"] {
		t.Fatal(helpers, err)
	}
	if !strings.Contains(before, "func exampleProduct(") {
		t.Fatal(before)
	}
	run("", "scaffold", "Crate", "product:references", "lock_version:bigint")

	// The parent's own scaffold would declare the placeholder a second time.
	run("already declares exampleProduct", "scaffold", "Product", "name:string")
}

func TestTableColumns(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir()}
	for name, src := range map[string]string{
		"1.sql": `CREATE TABLE "people" (
  "id" INTEGER PRIMARY KEY,
  "bio" TEXT,
  "name" TEXT NOT NULL CHECK (length("name") < 9),
  "title" varchar(9) NOT NULL
);
CREATE TABLE teams (
  title TEXT NOT NULL
);
CREATE TABLE keys (
  name TEXT NOT NULL,
  "reset_token" TEXT
);
CREATE TABLE tags (id INTEGER, price DECIMAL(9, 2), name TEXT NOT NULL, Api_Token TEXT);
CREATE TABLE posts (
  title TEXT NOT NULL,
  CHECK (
    title <> 'a;b'
  ),
  PASSWORD_DIGEST TEXT -- a; comment
);
CREATE TABLE moved (
  name TEXT NOT NULL
);
CREATE TABLE new_rebuilt (
  title TEXT NOT NULL
);
CREATE TABLE rebuilt (
  name TEXT NOT NULL
);
---- create above / drop below ----
CREATE TABLE people (
  dropped TEXT NOT NULL
);`,
		"2.sql": `ALTER TABLE teams ADD COLUMN motto TEXT;
ALTER TABLE people ADD COLUMN api_token TEXT;
ALTER TABLE moved RENAME COLUMN name TO title;
DROP TABLE rebuilt;
ALTER TABLE new_rebuilt RENAME TO rebuilt;
CREATE TABLE accounts (
  name TEXT NOT NULL,
  password_digest TEXT
);
ALTER TABLE accounts RENAME TO members;
CREATE TABLE loose (
  name TEXT NOT NULL
);
ALTER TABLE loose ALTER COLUMN name DROP NOT NULL;
CREATE TABLE kept (
  title TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS kept (
  name TEXT NOT NULL
);
CREATE TABLE remark (
  name TEXT /* NOT NULL
  later */
);
CREATE TABLE a.shared (
  name TEXT NOT NULL
);
CREATE TABLE b.shared (
  title TEXT NOT NULL
);
CREATE TABLE gone (
  name TEXT NOT NULL
);
ALTER TABLE gone DROP COLUMN name;`,
	} {
		if err := os.WriteFile(app.path(name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for table, want := range map[string]string{
		"people": "", "teams": "title", "keys": "", "tags": "", "posts": "", "missing": "",
		"moved": "title", "rebuilt": "title", "members": "", "loose": "", "gone": "", "kept": "title", "remark": "", "shared": "",
	} {
		columns, err := tableColumns(table, app.dir)
		if got := labelColumn(columns); err != nil || got != want {
			t.Errorf("%s: got %q from %v %v, want %q", table, got, columns, err, want)
		}
	}
	const record = "package domain\ntype Tag struct {\n ID int64 `db:\"id\"`\n APIKey *string `db:\"api_key\"`\n Other any\n}"
	if err := os.WriteFile(app.path("records.go"), []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := app.recordColumns("records.go", "Tag"); err != nil || !slices.Equal(got, []column{{name: "id"}, {name: "api_key"}}) {
		t.Error(got, err)
	}
	for output, model := range map[string]string{"records.go": "Other", "missing.go": "Tag"} {
		if got, err := app.recordColumns(output, model); err != nil || got != nil {
			t.Error(output, got, err)
		}
	}
	label, secret := column{"name", true}, column{name: "api_key"}
	if got := labelColumn([]column{label, secret}); got != "" {
		t.Error("listed a table with credentials", got)
	}
	if got := labelColumn([]column{{"body", true}, {name: "title"}}); got != "" {
		t.Error("listed an unsuitable column", got)
	}
}

func TestScaffoldPreflight(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	app := cli{dir: dir, env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
	for _, config := range []string{"{", `{"records":[{"package":"accounts","output":"accounts/records.gen.go","tables":["users"]}]}`} {
		if err := os.WriteFile(filepath.Join(dir, "grail.json"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		if err := app.run(t.Context(), []string{"g", "scaffold", "Product", "name:string"}); err == nil {
			t.Fatal("accepted invalid ownership")
		}
		if _, err := os.Stat(filepath.Join(dir, "db")); !os.IsNotExist(err) {
			t.Fatalf("failed scaffold touched migrations: %v", err)
		}
	}
}

func TestScaffoldRetry(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
	if err := os.WriteFile(app.path("go.mod"), []byte("module example.com/shop\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.run(t.Context(), []string{"g", "scaffold", "Product", "name:string"}); err != nil {
		t.Fatal(err)
	}
	// The page doesn't exist at preflight, but its parent cannot be created.
	blocker := app.path("web/views/vendors")
	if err := os.Symlink("missing", blocker); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(app.path("web/resources.go"))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"g", "scaffold", "Vendor", "name:string"}
	if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "vendors") {
		t.Fatalf("expected template directory failure, got %v", err)
	}
	if after, err := os.ReadFile(app.path("web/resources.go")); err != nil || string(after) != string(before) {
		t.Fatalf("changed existing routes on failure: %v", err)
	}
	if target, err := os.Readlink(blocker); err != nil || target != "missing" {
		t.Fatalf("changed existing link: %q, %v", target, err)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := app.run(t.Context(), args); err != nil {
		t.Fatalf("retry after repairing template directory: %v", err)
	}
	if files, err := os.ReadDir(app.path("db/migrate")); err != nil || len(files) != 2 {
		t.Fatalf("expected product and vendor migrations, got %v, %v", files, err)
	}
}

func TestScaffoldWriteConflict(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	migration := filepath.Join(dir, "migration.sql")
	root := sourceRoot(t, dir)
	occupied := filepath.Join(dir, "occupied.go")
	if err := os.WriteFile(occupied, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, collide := range []string{"model", "routes"} {
		if err := os.WriteFile(migration, nil, 0600); err != nil {
			t.Fatal(err)
		}
		files := map[string][]byte{"model.go": nil}
		if collide == "model" {
			files["occupied.go"] = nil // Another writer won after preflight.
		}
		if err := writeScaffold(root, "migration.sql", files, scaffoldUpdate{path: "."}); err == nil {
			t.Fatalf("expected %s conflict", collide)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
			t.Fatalf("%s conflict left files: %v, %v", collide, entries, err)
		}
		if data, err := root.ReadFile("occupied.go"); err != nil || string(data) != "existing" {
			t.Fatalf("lost existing file: %q, %v", data, err)
		}
	}
}

func TestScaffold(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		split bool
	}{{"default", false}, {"split", true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runScaffoldCase(t, root, tc.split)
		})
	}
}

func runScaffoldCase(t *testing.T, root string, split bool) {
	appDir := t.TempDir()
	env := map[string]string{"GRAIL_SQLITE_PATH": ""}
	app := cli{dir: appDir, env: env}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	goCmd := func(args ...string) {
		t.Helper()
		cmd := testcases.GoCommand(ctx, args...)
		cmd.Dir = appDir
		cmd.Env = app.environ()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	writeTestModule(t, appDir, "example.com/shop", root)
	dir, pkg := "domain", "domain"
	if split {
		dir, pkg = "internal/stock", "inventory"
		check(os.WriteFile(filepath.Join(appDir, "grail.json"), []byte(`{"records":[{"package":"inventory","output":"internal/stock/records.gen.go","tables":["products"]},{"package":"params","output":"identity/records.gen.go"}]}`), 0600))
	}

	for _, field := range []string{"id", "save", "count:integer:bad", "created_at", "age:unknown", "a/b"} {
		if app.run(ctx, []string{"g", "scaffold", "Product", field}) == nil {
			t.Fatal(field)
		}
	}
	args := []string{"g", "scaffold", "Product", "name:string", "inventory_count:integer"}
	check(app.run(ctx, args))
	shop := sourceRoot(t, appDir)
	file := filepath.Join(dir, "product/input.go")
	b, err := shop.ReadFile(file)
	check(err)
	edited := strings.Replace(string(b), "return errs", `if in.InventoryCount < 0 {
 errs.Add(`+pkg+`.Products.InventoryCount, "Stock cannot be negative.")
 }
 return errs`, 1)
	check(shop.WriteFile(file, []byte(edited), 0600))
	if app.run(ctx, args) == nil {
		t.Fatal("duplicate scaffold succeeded")
	}
	check(app.run(ctx, []string{"g", "scaffold", "Person", "delivery_on:date", "email", "count:integer"}))
	b, err = shop.ReadFile(file)
	check(err)
	if string(b) != edited {
		t.Fatal("overwrote product")
	}
	wantMigrations := 2
	if split {
		wantMigrations++
		check(app.run(ctx, []string{"g", "scaffold", "Review", "product:belongs_to", "person:references", "lock_version:integer"}))
	}
	paths, err := filepath.Glob(filepath.Join(appDir, "db/migrate/*.sql"))
	check(err)
	if len(paths) != wantMigrations {
		t.Fatal(paths)
	}
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL to migrate and exercise the generated application")
	}
	u, err := url.Parse(raw)
	check(err)
	name := "scaffold_" + strings.ToLower(rand.Text())
	u.Path = "/" + name
	env["DATABASE_URL"] = u.String()
	env["GRAIL_ENV"] = "development"
	check(app.run(ctx, []string{"db:create"}))
	if os.Getenv("GRAIL_TEST_EPHEMERAL") != "1" {
		t.Cleanup(func() {
			admin, connectErr := pgx.Connect(context.Background(), raw)
			if connectErr != nil {
				t.Error(connectErr)
				return
			}
			defer testcases.CloseContext(t, admin)
			if _, execErr := admin.Exec(context.Background(), "DROP DATABASE "+name); execErr != nil {
				t.Error(execErr)
			}
		})
	}
	_, err = migrate.Create(filepath.Join(appDir, "db/migrate"), "add_person_to_products", "ALTER TABLE products ADD COLUMN person_id bigint REFERENCES people(id);", "ALTER TABLE products DROP COLUMN person_id;")
	check(err)
	check(app.run(ctx, []string{"db:migrate"}))
	check(app.run(ctx, []string{"db:generate", "--check"}))
	if split {
		check(os.WriteFile(filepath.Join(appDir, "internal/stock/stock.go"), []byte("package inventory\nfunc (p Product) Owned() bool {return p.PersonID!=nil}\n"), 0600))
		check(os.WriteFile(filepath.Join(appDir, "ownership_test.go"), []byte(ownershipTest), 0600))
		check(app.run(ctx, []string{"g", "controller", "inventory", "--from", "products", "--only", "index,edit,update,destroy", "name"}))
		check(os.WriteFile(filepath.Join(appDir, "web/names_test.go"), []byte(namesTest), 0600))
	}
	env["GRAIL_APP_TEST_URL"] = u.String()
	subTest := []string{"test", "-trimpath", "-count=1", "-shuffle=on"}
	if raceEnabled {
		subTest = append(subTest, "-race")
	}
	subTest = append(subTest, "-gcflags=-N -l -dwarf=false", "-ldflags=-s -w", "./...")
	goCmd(subTest...)
	b, err = shop.ReadFile(file)
	check(err)
	if !strings.Contains(string(b), "Stock cannot be negative.") {
		t.Fatal("lost model changes")
	}
}

// Tabs, history and a screen reader's list of buttons show only these names.
const namesTest = `package web_test

import (
 "net/http/httptest"
 "net/url"
 "strings"
 "testing"

 "example.com/shop/web"
 "github.com/mbriggs/grail/web/webtest"
)

func TestPageNames(t *testing.T) {
 handler,err:=web.Routes(requestDB(t))
 if err!=nil{t.Fatal(err)}
 client:=webtest.New(t,handler,"http://shop.example")
 page:=client.Get("/products/new",200)
 values:=url.Values{"authenticity_token":{webtest.Token(t,page)},"product[name]":{"Tea & <Milk>"},"product[inventory_count]":{"many"}}
 contains(t,page,"<title>New product · Products</title>")
 contains(t,client.Post("/products",values,422),"<title>New product · Products</title>")
 values.Set("product[inventory_count]","3")
 path:=client.Post("/products",values,303).Header().Get("Location")
 contains(t,client.Get(path,200),"<title>Tea &amp; &lt;Milk&gt; · Products</title>")
 contains(t,client.Get(path+"/edit",200),"<title>Edit product · Products</title>")
 contains(t,client.Get("/products",200),"<title>Products</title>")
 // A date comes first here, so the ID names the person.
 person:=client.Post("/people",url.Values{"authenticity_token":{webtest.Token(t,page)},"person[delivery_on]":{"2025-03-01"},"person[email]":{"a@example.org"},"person[count]":{"1"}},303).Header().Get("Location")
 contains(t,client.Get(person,200),"<title>Person #"+strings.TrimPrefix(person,"/people/")+" · People</title>")
 rows:=client.Get("/inventory",200)
 contains(t,rows,"aria-label=\"Edit product Tea &amp; &lt;Milk&gt;\"")
 contains(t,rows,"aria-label=\"Delete product Tea &amp; &lt;Milk&gt;\"")
}

func contains(t *testing.T,w *httptest.ResponseRecorder,want string) {
 t.Helper()
 if body:=w.Body.String(); !strings.Contains(body,want) { t.Errorf("missing %s in %s",want,body) }
}
`

const ownershipTest = `package main

import (
 "errors"
 "os"
 "testing"

 "example.com/shop/identity"
 "example.com/shop/identity/review"
 "example.com/shop/identity/person"
 "example.com/shop/internal/stock"
 "github.com/mbriggs/grail/model"
 "github.com/mbriggs/grail/record/pg"
 "github.com/mbriggs/grail/testdb/pg"
)

func TestOwnership(t *testing.T) {
 ctx:=t.Context()
 tx:=pg.WrapTx(pgtest.Tx(t,os.Getenv("GRAIL_APP_TEST_URL")))
 owner,err:=(person.Input{Email:"dev@example.org"}).Save(ctx,tx,0)
 if err!=nil{t.Fatal(err)}
 p,err:=inventory.Products.Create(ctx,tx,inventory.Products.PersonID.Set(owner.ID),inventory.Products.Name.Set("Tea"),inventory.Products.InventoryCount.Set(3))
 if err!=nil{t.Fatal(err)}
 if !p.Owned(){t.Fatal("missing foreign key")}
 got,err:=params.People.Find(ctx,tx,*p.PersonID)
 if err!=nil||got.Email!="dev@example.org"{t.Fatal(got,err)}
 // A local and an external parent are checked together, including outside HTTP.
 input:=review.Input{ProductID:p.ID,PersonID:owner.ID}
 row,err:=input.Save(ctx,tx,0,0)
 if err!=nil{t.Fatal(err)}
 input.ProductID,input.PersonID=0,0
 _,err=input.Save(ctx,tx,row.ID,row.LockVersion)
 issues,ok:=errors.AsType[model.Errors[params.Review]](err)
 if !ok || !issues.Has(params.Reviews.ProductID) || !issues.Has(params.Reviews.PersonID){t.Fatal("missing parent errors",err)}
 saved,err:=params.Reviews.Find(ctx,tx,row.ID)
 if err!=nil||saved.ProductID!=p.ID||saved.PersonID!=owner.ID||saved.LockVersion!=row.LockVersion{t.Fatal("invalid reassignment",saved,err)}
}
`

func TestScaffoldRoutePreflight(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                       string
		marker                     string
		want                       string
		sqliteApp, sqliteGenerator bool
	}{
		{name: "SQLite routes", sqliteApp: true, sqliteGenerator: false, marker: "// grail:resources", want: "SQLite"},
		{name: "PostgreSQL routes", sqliteApp: false, sqliteGenerator: true, marker: "// grail:resources", want: "PostgreSQL"},
		{name: "string literal", sqliteApp: false, sqliteGenerator: false, marker: "`// grail:resources`", want: "marker"},
		{name: "trailing comment", sqliteApp: false, sqliteGenerator: false, marker: "_ = mux // grail:resources", want: "marker"},
		{name: "longer comment", sqliteApp: false, sqliteGenerator: false, marker: "// grail:resources elsewhere", want: "marker"},
		{name: "duplicate", sqliteApp: false, sqliteGenerator: false, marker: "// grail:resources\n // grail:resources", want: "marker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
			if err := os.WriteFile(app.path("go.mod"), []byte("module example.com/shop\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(app.path("web"), 0700); err != nil {
				t.Fatal(err)
			}
			appResource := resource{Module: "example.com/shop", SQLite: tc.sqliteApp}
			boot, err := appResource.render("database")
			if err != nil {
				t.Fatal(err)
			}
			if err = os.MkdirAll(app.path("internal/boot"), 0700); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(app.path("internal/boot/database.go"), boot, 0600); err != nil {
				t.Fatal(err)
			}
			routes, err := appResource.render("resources")
			if err != nil {
				t.Fatal(err)
			}
			before := strings.Replace(string(routes), "// grail:resources", tc.marker, 1)
			if writeFileErr := os.WriteFile(app.path("web/resources.go"), []byte(before), 0600); writeFileErr != nil {
				t.Fatal(writeFileErr)
			}
			if tc.sqliteGenerator {
				app.env["GRAIL_SQLITE_PATH"] = "db/dev.sqlite3"
			}
			err = app.run(t.Context(), []string{"g", "scaffold", "Vendor", "name"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want %s error, got %v", tc.want, err)
			}
			if after, err := os.ReadFile(app.path("web/resources.go")); err != nil || string(after) != before {
				t.Fatal("routes changed", err)
			}
			for _, path := range []string{"db", "domain", "web/controllers/vendors/vendors_controller.go", "web/views"} {
				if _, err := os.Stat(app.path(path)); !os.IsNotExist(err) {
					t.Fatalf("unexpected %s: %v", path, err)
				}
			}
		})
	}
}

func TestEditedScaffoldRoutes(t *testing.T) {
	t.Parallel()
	const src = `package web
 import local "database/sql"

 func Routes(db *local.DB) {
  mux := newMux()
  _ = "// grail:resources"
  // grail:resources
  serve(mux)
 }
`
	r := resource{Module: "example.org/shop", Controller: "Vendors", Table: "vendors"}
	if _, err := r.addRoute([]byte(src)); err == nil || !strings.Contains(err.Error(), "SQLite") {
		t.Fatal(err)
	}
	r.SQLite = true
	alias := strings.Replace(src, "import local", "import httpweb \"github.com/mbriggs/grail/web\"\n import local", 1)
	if got, err := r.addRoute([]byte(alias)); err != nil || !bytes.Contains(got, []byte("httpweb.NewRoutes(mux)")) {
		t.Fatalf("aliased router: %v\n%s", err, got)
	}
	for _, name := range []string{"_", "."} {
		if _, err := r.addRoute([]byte(strings.Replace(alias, "httpweb", name, 1))); err == nil {
			t.Fatal("invalid web import", name)
		}
	}
	for _, param := range []string{"*local.DB", "CustomDB"} {
		routes, err := r.addRoute([]byte(strings.Replace(src, "*local.DB", param, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(routes, []byte(`"github.com/mbriggs/grail/web"`)) || !strings.Contains(string(routes), `_ = "// grail:resources"`) || !strings.Contains(string(routes), "web.NewRoutes(mux).Resources(pathVendors, \"id\", vendors.Actions(application(db), pathVendors))\n\t// grail:resources") {
			t.Fatalf("wrong insertion point:\n%s", routes)
		}
	}
}
