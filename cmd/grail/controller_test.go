package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/recordgen"
)

const existingTables = `CREATE TABLE members (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text NOT NULL);
CREATE TABLE passkeys (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  member_id bigint NOT NULL REFERENCES members (id),
  public_key bytea NOT NULL,
  sign_count bigint DEFAULT 0 NOT NULL,
  name text NOT NULL,
  last_used_at timestamptz,
  created_at timestamptz DEFAULT now() NOT NULL
);
CREATE TABLE orders (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text NOT NULL, lock_version integer DEFAULT 0 NOT NULL);
CREATE TABLE lines (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, order_id integer NOT NULL REFERENCES orders (id), title text NOT NULL);
CREATE TABLE parcels (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, order_id integer NOT NULL REFERENCES orders (id), title text NOT NULL);
CREATE TABLE seals (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, order_id integer NOT NULL REFERENCES orders (id), wax bytea NOT NULL, title text);
CREATE TABLE categories (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text NOT NULL);
CREATE TABLE goods (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  category_id bigint NOT NULL,
  category text,
  title text NOT NULL UNIQUE,
  enabled boolean,
  slug text GENERATED ALWAYS AS (lower(title)) STORED,
  created_on date NOT NULL
);
CREATE TABLE badges (id uuid PRIMARY KEY, name text NOT NULL);
CREATE TABLE shelves (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, category_id bigint REFERENCES categories (id), owner_id bigint, client_sku text, title text NOT NULL, photo bytea);
CREATE TABLE regions (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, region_id bigint REFERENCES regions (id), name text NOT NULL);
CREATE TABLE owners (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text NOT NULL);
CREATE TABLE articles (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  slug text NOT NULL,
  status text DEFAULT 'draft' NOT NULL,
  badge_id uuid REFERENCES badges (id),
  owner_id bigint REFERENCES members (id)
);
CREATE UNIQUE INDEX articles_published_slug ON articles (slug) WHERE status = 'published';
CREATE TABLE maths (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, exp text NOT NULL, bytes bytea NOT NULL, rate numeric DEFAULT 0.1 NOT NULL);
CREATE TABLE venues (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  notes text,
  title text NOT NULL,
  color text DEFAULT 'red' NOT NULL,
  seats integer,
  opened_on date,
  closes_at timestamptz,
  rating numeric,
  reference uuid,
  access_token text,
  visit_count integer DEFAULT 0 NOT NULL,
  lock_version bigint DEFAULT 0 NOT NULL
);`

func sqliteTables(ddl string) string {
	return strings.NewReplacer("bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY", "integer PRIMARY KEY", "integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY", "integer PRIMARY KEY",
		"bytea", "blob", "timestamptz DEFAULT now()", "datetime DEFAULT CURRENT_TIMESTAMP", "timestamptz", "datetime", "bigint", "integer", "numeric", "text", "uuid", "text").Replace(ddl)
}

func TestControllerForExistingTable(t *testing.T) {
	t.Parallel()
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			t.Parallel()
			exerciseControllers(t, engine == "sqlite")
		})
	}
}

func exerciseControllers(t *testing.T, sqlite bool) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	app := cli{dir: filepath.Join(t.TempDir(), "shop"), env: map[string]string{"GOFLAGS": shopFlags("example.org/shop"), "GOWORK": "off", "GRAIL_ROOT": root, "GRAIL_ENV": "development", "DATABASE_URL": "", "GRAIL_SQLITE_PATH": ""}}
	args, ddl := []string{"new", "--source", root, "--module", "example.org/shop"}, existingTables
	if sqlite {
		app.env["GRAIL_SQLITE_PATH"] = "db/development.sqlite3"
		args, ddl = append(args, "--sqlite"), sqliteTables(ddl)
	} else {
		dsn := testdb.Postgres(t).Config().ConnString()
		app.env["DATABASE_URL"], app.env["GRAIL_APP_TEST_URL"] = dsn, dsn
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	if err = run(ctx, append(args, app.dir)); err != nil {
		t.Fatal(err)
	}
	grail := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "./bin/grail", args...) //nolint:gosec // All shop commands are literal test cases.
		cmd.Dir, cmd.Env = app.dir, app.environ()
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("%v: %v\n%s", args, runErr, out)
		}
		return string(out)
	}
	if _, err = migrate.Create(app.path("db/migrate"), "create_club", ddl, "DROP TABLE venues; DROP TABLE maths; DROP TABLE articles; DROP TABLE owners; DROP TABLE regions; DROP TABLE shelves; DROP TABLE badges; DROP TABLE goods; DROP TABLE categories; DROP TABLE seals; DROP TABLE parcels; DROP TABLE lines; DROP TABLE orders; DROP TABLE passkeys; DROP TABLE members;"); err != nil {
		t.Fatal(err)
	}
	grail("g", "controller", "StockReports", "Index", "DailyTotals", "New")
	grail("g", "controller", "Dashboard", "Show")
	grail("g", "controller", "Devices", "--json", "Show", "Create", "Destroy", "TestDelivery")
	grail("g", "controller", "Status", "--json", "Show")
	grail("db:prepare")
	before := migrationNames(t, app)
	grail("g", "controller", "Members", "--from", "members", "name")
	grail("g", "controller", "Orders", "--from", "orders", "name", "--member", "approve:post", "--member", "print-label:get", "--collection", "import:post", "--collection", "totals:get")
	grail("g", "controller", "Lines", "--from", "lines", "--under", "order", "title")
	grail("g", "controller", "Parcels", "--from", "parcels", "order_id", "title")
	grail("g", "controller", "Seals", "--from", "seals", "--under", "order", "title")
	grail("g", "controller", "Categories", "--from", "categories", "name")
	mentions(t, grail("g", "controller", "Articles", "--from", "articles", "slug", "status"), "every row of articles")
	out := grail("g", "controller", "Goods", "--from", "goods", "category_id", "title", "enabled")
	if strings.Contains(out, "no New") {
		t.Error("dropped New for columns that Grail or the database fills in", out)
	}
	mentions(t, grail("g", "controller", "Maths", "--from", "maths", "exp"), "leaves out bytes, which")
	out = grail("g", "controller", "Passkeys", "--from", "passkeys", "name", "last_used_at")
	mentions(t, out, "leaves out member_id, public_key, which", "no New and Create", "every row of passkeys")
	out = grail("g", "controller", "Places", "--from=venues", "notes", "title", "color", "seats", "opened_on", "closes_at", "rating", "reference")
	if strings.Contains(out, "no New") {
		t.Error("dropped New for columns that have defaults", out)
	}
	grail("g", "controller", "Shelves", "--from", "shelves", "category_id", "client_sku", "title")
	grail("g", "controller", "Regions", "--from", "regions", "region_id", "name")
	// More controllers for tables that have one, each with only some of the actions.
	grail("g", "controller", "ShelfList", "--from", "shelves", "--only", "index", "category_id", "client_sku", "title")
	grail("g", "controller", "ShelfCards", "--from", "shelves", "--only=Index,Show", "category_id", "title")
	grail("g", "controller", "OpenShelves", "--from", "shelves", "--only", "index,new,create,destroy", "category_id", "title")
	grail("g", "controller", "NewGoods", "--from", "goods", "--only", "index,new,create", "category_id", "title", "enabled")
	grail("g", "controller", "TitleIdeas", "--from", "categories", "--only", "index,new,create", "name")
	grail("g", "controller", "SpareShelves", "--from", "shelves", "category_id", "title")
	mentions(t, grail("g", "controller", "OrderLog", "--from", "orders", "--only", "index,show,destroy", "--member", "reopen:post", "name"), "Finish these actions", "POST   /order_log/{id}/reopen")
	grail("g", "controller", "OrderNames", "--from", "orders", "--only", "index,edit,update,destroy", "name")
	grail("g", "controller", "LineLog", "--from", "lines", "--under", "order", "--only", "index", "--member", "archive:post", "--member", "history:get", "title")
	mentions(t, grail("g", "controller", "OpenLines", "--from", "lines", "--under", "order", "--only", "show,new,create", "title"), "There's no list")
	grail("g", "controller", "KeyList", "--from", "passkeys", "--only", "index,show,destroy", "name", "created_at", "last_used_at")
	// Several controllers in one package, some for the same table.
	grail("g", "controller", "shop/orders", "--from", "orders", "name", "--member", "approve:post")
	grail("g", "controller", "shop/archive", "--from", "orders", "--only", "index,show", "name")
	grail("g", "controller", "shop/lines", "--from", "lines", "--under", "order", "title", "--member", "done:post")
	grail("g", "controller", "shop/lines_only", "--from", "lines", "--under", "order", "--only", "index", "--member", "history:get", "title")
	grail("g", "controller", "shop/names", "--from", "orders", "--base", "Application", "--only", "index,edit,update,destroy", "name")
	grail("g", "controller", "shop/goods", "--from", "goods", "category_id", "title", "enabled")
	grail("g", "controller", "admin/shop/orders", "--from", "orders", "name")
	// A parent's field can share its name with one of the base.
	if err = os.MkdirAll(app.path("web/controllers/desk"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(app.path("web/controllers/desk/desk_controller.go"), []byte("package desk\n\nimport \"example.org/shop/web/controllers\"\n\ntype DeskController struct {\n\tcontrollers.ApplicationController\n\torder string\n}\n\nfunc (c *DeskController) Ordered() string { return c.order }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	grail("g", "controller", "desk/lines", "--from", "lines", "--under", "order", "title")
	mentions(t, grail("g", "controller", "orders/lines", "--from", "lines", "--under", "order", "--base", "Application", "title"), "web/controllers/orders doesn't register its own routes yet", "that calls registerLines(root, app)", "No test was written")
	src, err := os.ReadFile(app.path("web/controllers/orders/lines_controller.go"))
	if err != nil {
		t.Fatal(err)
	}
	// The package is named after the parent, so the address has it once.
	mentions(t, string(src), `root.Scope("orders/{order_id}").Resources("lines", "id",`, `web.Paths("/orders").Nested(`)
	out = grail("routes")
	mentions(t, out, "/passkeys/{id}", "/stock_reports/daily-totals", "/dashboard", "/devices/test-delivery", "/orders/{id}/approve", "/orders/{id}/print-label", "/orders/import", "/orders/totals", "/orders/{order_id}/line_log/{id}/archive", "/shop/orders/{id}/approve", "/shop/orders/{order_id}/lines/{id}/done", "/admin/shop/orders/{id}/edit")
	if strings.Contains(out, "/passkeys/new") {
		t.Error("routed a form that can't save", out)
	}
	if after := migrationNames(t, app); !slices.Equal(before, after) {
		t.Error("wrote a migration", after)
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
	seed := func(name, create string) {
		t.Helper()
		path := "web/" + name + "s_test.go"
		src, readErr := files.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		missing := `t.Fatal("create a ` + name + ` here, with the columns its form leaves out")`
		mentions(t, string(src), missing)
		if writeErr := files.WriteFile(path, []byte(strings.Replace(string(src), missing, create+`
		saved, saveErr := domain.`+recordgen.RelationName(name+"s")+`.Save(t.Context(), db, draft)
		if saveErr != nil {
			t.Fatal(saveErr)
		}
		return saved`, 1)), 0600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	seed("passkey", `newMember := domain.Members.New()
		newMember.Name = "Ana"
		parent, saveErr := domain.Members.Save(t.Context(), db, newMember)
		if saveErr != nil {
			t.Fatal(saveErr)
		}
		draft := domain.Passkeys.New()
		draft.MemberID, draft.PublicKey, draft.Name = parent.ID, []byte("key"), "Laptop"`)
	seed("seal", `newOrder := domain.Orders.New()
		newOrder.Name = "First"
		parent, saveErr := domain.Orders.Save(t.Context(), db, newOrder)
		if saveErr != nil {
			t.Fatal(saveErr)
		}
		draft := domain.Seals.New()
		draft.OrderID, draft.Wax = parent.ID, []byte("red")`)
	seed("math", `draft := domain.Maths.New()
		draft.Exp, draft.Bytes = "x", []byte("y")`)
	if writeErr := files.WriteFile("web/added_actions_test.go", []byte(addedActionsTest), 0600); writeErr != nil {
		t.Fatal(writeErr)
	}
	grail("lint")
	cmd := testcases.GoCommand(ctx, "test", "-count=1", "./...")
	cmd.Dir, cmd.Env = app.dir, app.environ()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated controllers: %v\n%s", err, out)
	}
}

// The actions from --member and --collection exist, and one for a row can't reach the row
// of another parent.
const addedActionsTest = `package web_test

import (
	"fmt"
	"net/url"
	"testing"

	"example.org/shop/domain"
	"example.org/shop/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestAddedActions(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	if db == nil {
		t.Fatal("no database")
	}
	client := webtest.New(t, handler, "http://shop.example")
	line := lineLogRow(t, db, client)
	order := fmt.Sprintf("/orders/%d", line.OrderID)
	client.Get(order+"/print-label", 200)
	client.Get("/orders/totals", 200)
	client.Get(fmt.Sprintf("%s/line_log/%d/history", order, line.ID), 200)
	draft := domain.Orders.New()
	draft.Name = "Second"
	other, err := domain.Orders.Save(t.Context(), db, draft)
	if err != nil {
		t.Fatal(err)
	}
	client.Get(fmt.Sprintf("/orders/%d/print-label", other.ID), 200)
	client.Get(fmt.Sprintf("/orders/%d/line_log/%d/history", other.ID, line.ID), 404)
	values := url.Values{"authenticity_token": {webtest.Token(t, client.Get("/orders/new", 200))}}
	client.Post(order+"/approve", values, 501)
	client.Post("/orders/import", values, 501)
	client.Post(fmt.Sprintf("/orders/%d/approve", other.ID+1), values, 404)
	client.Post(fmt.Sprintf("%s/line_log/%d/archive", order, line.ID), values, 501)
	client.Post(fmt.Sprintf("/orders/%d/line_log/%d/archive", other.ID, line.ID), values, 404)
	client.Post(fmt.Sprintf("/order_log/%d/reopen", line.OrderID), values, 501)
	client.Post(fmt.Sprintf("/shop/orders/%d/approve", line.OrderID), values, 501)
	client.Get(fmt.Sprintf("/shop/orders/%d/lines/%d", line.OrderID, line.ID), 200)
	client.Get(fmt.Sprintf("/shop/orders/%d/lines/%d", other.ID, line.ID), 404)
	client.Get(fmt.Sprintf("/shop/orders/%d/lines_only/%d/history", other.ID, line.ID), 404)
	client.Post(fmt.Sprintf("/shop/orders/%d/lines/%d/done", line.OrderID, line.ID), values, 501)
	client.Post(fmt.Sprintf("/shop/orders/%d/lines/%d/done", other.ID, line.ID), values, 404)
}
`

func migrationNames(t *testing.T, app cli) []string {
	t.Helper()
	names, err := filepath.Glob(app.path("db/migrate/*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func mentions(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in %s", part, text)
		}
	}
}

const venueRecord = `package domain

type Venue struct {
	ID int64 ` + "`db:\"id\"`" + `
	Title string ` + "`db:\"title\"`" + `
	OwnerID *int64 ` + "`db:\"owner_id\"`" + `
	Rows []Row ` + "`db:\"-\"`" + `
	RowsID int64 ` + "`db:\"rows_id\"`" + `
	BadgeID string ` + "`db:\"badge_id\"`" + `
	CouncilID int64 ` + "`db:\"council_id\"`" + `
	Council *User ` + "`db:\"-\"`" + `
	Owner *User ` + "`db:\"-\"`" + `
	CityID *int64 ` + "`db:\"city_id\"`" + `
	Price *any ` + "`db:\"price\"`" + `
	Tags []string ` + "`db:\"tags\"`" + `
	Slug string ` + "`db:\"slug\"`" + `
	Save bool ` + "`db:\"save\"`" + `
	ExternalID int64 ` + "`db:\"external_id\"`" + `
}

var storeVenue = record.NewTable(record.Definition[Venue]{Name: "venues", Keys: []string{"id"}, Writable: []string{"title", "owner_id", "city_id", "price", "tags", "save", "external_id", "rows_id", "badge_id", "council_id"}, Versioned: false, Indexes: []record.UniqueIndex{{Columns: []string{"title"}}, {Columns: []string{"tags", "slug"}}}})

func (opsVenue) Save() {}
func (opsVenue) writePlan() {}

type Seat struct {
	ID int64 ` + "`db:\"id\"`" + `
	Title string ` + "`db:\"title\"`" + `
	Price int64 ` + "`db:\"price\"`" + `
}

var storeSeat = record.NewTable(record.Definition[Seat]{Keys: []string{"id"}, Writable: []string{"title", "price"}})

func (opsSeat) Save() {}
func (opsSeat) writePlan() { record.AppendChange(&fields, Seats.Price, before.Price, row.Price, insert) }

type City struct {
	ID int64 ` + "`db:\"id\"`" + `
	Name string ` + "`db:\"name\"`" + `
}

var storeCity = record.NewTable(record.Definition[City]{Keys: []string{"id"}, Writable: []string{"name"}, })

func (opsCity) Save() {}
func (opsCity) writePlan() {}

type Badge struct {
	ID string ` + "`db:\"id\"`" + `
	Title string ` + "`db:\"title\"`" + `
}

var storeBadge = record.NewTable(record.Definition[Badge]{Keys: []string{"id"}, Writable: []string{"title"}, })

func (opsBadge) Save() {}
func (opsBadge) writePlan() {}

type TenantItem struct {
	TenantID int64 ` + "`db:\"tenant_id\"`" + `
	ID int64 ` + "`db:\"id\"`" + `
	Title string ` + "`db:\"title\"`" + `
}

var storeTenantItem = record.NewTable(record.Definition[TenantItem]{Keys: []string{"tenant_id", "id"}, Writable: []string{"title"}, })

func (opsTenantItem) Save() {}
func (opsTenantItem) writePlan() {}

type Council struct {
	ID int64 ` + "`db:\"id\"`" + `
}

var storeCouncil = record.NewTable(record.Definition[Council]{Keys: []string{"id"}})

func (opsCouncil) Save() {}

type Report struct {
	ID int64 ` + "`db:\"id\"`" + `
}
`

func TestControllerRefusals(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
	write := func(path, src string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(app.path(path)), 0750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(app.path(path), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/shop\n")
	write("domain/records.gen.go", venueRecord)
	for _, test := range [][]string{
		{"usage:"}, {"usage:", "Venues"}, {"usage:", "../Venues", "Index"}, {"usage:", "Venues", "Index", "--under", "city"},
		{"isn't an action name", "Venues", "a-b"}, {"listed twice", "Venues", "Map", "map"}, {"a page for each record", "Venues", "Index", "Show"},
		{"it isn't a page", "Venues", "Create"}, {"so it isn't a page", "Venues", "destroy"}, {"already use that name", "Venues", "Filters"},
		{"--from needs a value", "Venues", "--from"}, {"--under needs a value", "Venues", "--from", "venues", "--under", "--sqlite"},
		{"no Hall record", "Halls", "--from", "halls"}, {"Did you mean venues?", "Venues", "--from", "venue", "title"}, {"Report can only be read", "Reports", "--from", "reports"},
		{"no single integer id", "Badges", "--from", "badges", "title"}, {"no single integer id", "Things", "--from", "tenant_items", "title"}, {"venues has no nope column", "Venues", "--from", "venues", "nope"},
		{"no title:string column", "Venues", "--from", "venues", "title:string"}, {"refers to a User", "Venues", "--from", "venues", "owner_id"},
		{"page with a form", "Devices", "--json", "New"}, {"usage:", "Devices", "--json"}, {"usage:", "Venues", "--json", "--from", "venues", "title"}, {"it changes data", "Devices", "Create"},
		{"integer id of the same size", "Venues", "--from", "venues", "badge_id"},
		{"--only needs a value", "Venues", "--from", "venues", "--only"}, {"usage:", "Venues", "Index", "--only", "index"}, {`not "list"`, "Venues", "--from", "venues", "--only", "list", "title"},
		{"both or neither", "Venues", "--from", "venues", "--only", "index,new", "title"}, {"both or neither", "Venues", "--from", "venues", "--only", "index,update", "title"},
		{"needs index", "Venues", "--from", "venues", "--only", "show,destroy", "title"}, {"needs index", "Venues", "--from", "venues", "--only", "edit,update", "title"},
		{"can't show tags", "Venues", "--from", "venues", "--only", "index", "tags"}, {"to show, such as\n\n  bin/grail g controller Venues --from venues --only index,show title", "Venues", "--from", "venues", "--only", "index,show"},
		{"SQLite can keep any type", "Venues", "--from", "venues", "price"}, {"create needs price", "Seats", "--from", "seats", "--only", "index,new,create", "title"},
		{`web.Custom[*OrdersController]{"POST cancel": web.WithID((*OrdersController).Cancel)`, "Orders", "Create", "Cancel"}, {"refers to a User", "Venues", "--from", "venues", "council_id"}, {"the database fills it in", "Venues", "--from", "venues", "slug"}, {"method with that name", "Venues", "--from", "venues", "save"},
		{"taken care of", "Venues", "--from", "venues", "title", "title"}, {"controllers already use that name", "Venues", "Heading"}, {"controllers already use that name", "Venues", "Notice"}, {"controllers already use that name", "Venues", "Header"},
		{"no control for []string", "Venues", "--from", "venues", "tags"}, {"isn't a required reference", "Venues", "--from", "venues", "--under", "city", "title"}, {"isn't a required reference", "Venues", "--from", "venues", "--under", "external", "title"},
		{"taken care of", "Venues", "--from", "venues", "id"},
		{"--from venues title\n\nThat leaves out\n", "Venues", "--from", "venues"},
		{"usage:", "--from=venues"},
		{"work with --from TABLE", "Venues", "--member", "approve:post"}, {"such as approve:post", "Venues", "--from", "venues", "--member", "approve", "title"},
		{"Choose it with --only", "Venues", "--from", "venues", "--member", "edit:get", "title"}, {"listed twice", "Venues", "--from", "venues", "--member", "open:post", "--collection", "open:get", "title"},
		{"already use that name", "Venues", "--from", "venues", "--member", "helpers:get", "title"}, {"--root is a page about no record", "clubs/Venues", "--from", "venues", "--root", "title"},
		{"such as\n\n  bin/grail g controller clubs/venues --from venues title", "clubs/Venues", "--from", "venues"}, {"need --from TABLE", "clubs/Venues", "index", "--only", "index"},
	} {
		if err := app.run(t.Context(), append([]string{"g", "controller"}, test[1:]...)); err == nil || !strings.Contains(err.Error(), test[0]) {
			t.Errorf("%v: %v", test[1:], err)
		}
	}
	for _, src := range []string{"type Input struct{ Title string }", "func venueResult() {}"} {
		write("domain/venue/edit.go", "package venue\n\n"+src+"\n")
		if err := app.run(t.Context(), []string{"g", "controller", "Venues", "--from", "venues", "title", "external_id", "rows_id"}); err == nil || !strings.Contains(err.Error(), "domain/venue/edit.go already declares") {
			t.Error(src, err)
		}
	}
	// Methods and other names can stay.
	write("domain/venue/edit.go", "package venue\n\ntype edit struct{}\n\nfunc (edit) Input() {}\n")
	if _, err := os.Stat(app.path("web")); !os.IsNotExist(err) {
		t.Error("a refusal wrote files", err)
	}
	// An application with its own routes gets its controller and nothing it shares.
	const routes = "package web\n"
	write("web/routes.go", routes)
	write("web/controllers/application_controller.go", "package controllers\n\ntype ApplicationController struct {\n\tweb.Controller\n\tViewer string\n}\n\nfunc (*ApplicationController) Greet() {}\n")
	for _, name := range []string{"Viewer", "Greet"} {
		if err := app.run(t.Context(), []string{"g", "controller", "Lobby", name}); err == nil || !strings.Contains(err.Error(), "already use that name") {
			t.Error(name, err)
		}
	}
	if err := app.run(t.Context(), []string{"g", "controller", "Venues", "--from", "venues", "title", "external_id", "rows_id"}); err != nil {
		t.Fatal(err)
	}
	if err := app.run(t.Context(), []string{"g", "controller", "Dashboard", "Show"}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"web/controllers/venues/venues_controller.go": true, "web/views/dashboard/show.html.grail": true, "domain/venue/input.go": true,
		"web/resources.go": false, "web/venues_test.go": false, "main.go": false,
	} {
		if _, err := os.Stat(app.path(path)); os.IsNotExist(err) == want {
			t.Error(path, err)
		}
	}
	if err := app.run(t.Context(), []string{"g", "controller", "Devices", "--json", "Create", "Ping", "Index"}); err != nil {
		t.Fatal(err)
	}
	script, readErr := os.ReadFile(app.path("web/controllers/devices/devices_controller.go"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	mentions(t, string(script), "web.ReadJSON[pingInput](c.Request, maxBody)", "web.JSONErrors[*DevicesController]", `"Ping": (*DevicesController).Ping`)
	if strings.Contains(string(script), "HTMLOnly") || strings.Contains(string(script), "LoadViews") {
		t.Error("wrote a page", string(script))
	}
	if err := app.run(t.Context(), []string{"g", "controller", "Dashboard", "Show"}); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Error(err)
	}
	src, err := os.ReadFile(app.path("domain/venue/input.go"))
	if err != nil {
		t.Fatal(err)
	}
	mentions(t, string(src), "IsUniqueConflict", "ExternalID int64")
	if src, err = os.ReadFile(app.path("web/controllers/venues/venues_controller.go")); err != nil {
		t.Fatal(err)
	}
	mentions(t, string(src), "\n\tweb.Paths\n")
	if strings.Contains(string(src), "c.Heading") {
		t.Error("set a heading the application doesn't have")
	}
}

func TestNestedEditOnlyController(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
	const records = `package domain

type City struct {
	ID int32 ` + "`db:\"id\"`" + `
}

var storeCity = record.NewTable(record.Definition[City]{Keys: []string{"id"}})

var Cities = tableCity{}

func (opsCity) Save() {}

type Venue struct {
	ID int64 ` + "`db:\"id\"`" + `
	Title string ` + "`db:\"title\"`" + `
	Body []byte ` + "`db:\"body\"`" + `
	CityID int32 ` + "`db:\"city_id\"`" + `
}

var storeVenue = record.NewTable(record.Definition[Venue]{Keys: []string{"id"}, Writable: []string{"title", "body", "city_id"}})

func (opsVenue) Save() {}
func (opsVenue) writePlan() { record.AppendChange(&fields, Venues.Body, before.Body, row.Body, insert) }

type Stall struct {
	ID int64 ` + "`db:\"id\"`" + `
	Title string ` + "`db:\"title\"`" + `
	CityID int32 ` + "`db:\"city_id\"`" + `
}

var storeStall = record.NewTable(record.Definition[Stall]{Keys: []string{"id"}, Writable: []string{"title", "city_id"}})

func (opsStall) Save() {}
`
	if err := os.Mkdir(app.path("domain"), 0750); err != nil {
		t.Fatal(err)
	}
	for path, src := range map[string]string{"go.mod": "module example.com/shop\n", "domain/records.gen.go": records} {
		if err := os.WriteFile(app.path(path), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.run(t.Context(), []string{"g", "controller", "Venues", "--from", "venues", "--under", "city", "title"}); err != nil {
		t.Fatal(err)
	}
	if err := app.run(t.Context(), []string{"g", "controller", "Stalls", "--from", "stalls", "--only", "index,new,create", "city_id", "title"}); err != nil {
		t.Fatal(err)
	}
	for path, parts := range map[string][]string{
		"web/stalls_test.go":                          {"createStalls(t, db, client)", "strconv.FormatInt(exampleCity(t, db, client), 10)"},
		"web/controllers/venues/venues_controller.go": {"id int32", "domain.Cities.Find(ctx, c.DB, id)"},
		"web/venues_test.go":                          {"strconv.FormatInt(int64(row.CityID), 10)", "create a venue here"},
		"web/resources.go":                            {`Scope("cities/{city_id}")`},
	} {
		src, err := os.ReadFile(app.path(path))
		if err != nil {
			t.Fatal(err)
		}
		mentions(t, string(src), parts...)
	}
	if _, err := os.Stat(app.path("web/views/venues/new.html.grail")); !os.IsNotExist(err) {
		t.Error("wrote a page that can't save", err)
	}
}
