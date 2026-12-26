package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
)

const agentProducts = `package agents

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"

	domain "example.org/shop/domain"
	"github.com/mbriggs/grail/mcp"
	"github.com/mbriggs/grail/record"
)

var products = Resource[domain.Product, noFilter]{
	About: mcp.About{Kind: "product", Description: "A product", Key: "the product's ID", Shape: regexp.MustCompile("^[0-9]+$")},
	Scope: "products.read",
	Load: func(ctx context.Context, db record.DB, _ User, key string) (domain.Product, error) {
		id, ok := mcp.ParseID(key)
		if !ok {
			return domain.Product{}, sql.ErrNoRows
		}
		product, err := domain.Products.Where(domain.Products.ID.Eq(id)).Take(ctx, db)
		if err != nil {
			return domain.Product{}, err
		}
		return *product, nil
	},
	KeyOf:   func(p domain.Product) string { return strconv.FormatInt(p.ID, 10) },
	Summary: func(p domain.Product) any { return map[string]any{"name": p.Name} },
	Fields: func(_ context.Context, _ record.DB, _ User, p domain.Product) (any, error) {
		return map[string]any{"name": p.Name}, nil
	},
	Writes: []mcp.Action[User, domain.Product]{renameProduct},
}

type renameArgs struct {
	Name string ` + "`json:\"name\" doc:\"The new name\" max:\"20\"`" + `
}

var renameProduct = Write[domain.Product, renameArgs]{
	Tool: "rename_product", Description: "Rename a product", Safety: mcp.Repeatable, Scope: "products.write",
	Run: func(ctx context.Context, tx record.Tx, _ User, p domain.Product, args renameArgs) (map[string]any, error) {
		_, err := domain.Products.Update(ctx, tx, p.ID, domain.Products.Name.Set(args.Name))
		return nil, err
	},
}
`

const agentProductsTest = `package web_test

import (
	"slices"
	"strings"
	"testing"

	domain "example.org/shop/domain"
	"example.org/shop/web"
	"example.org/shop/web/agents"
	"example.org/shop/web/controllers"
	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/mcp"
	"github.com/mbriggs/grail/mcp/mcptest"
	"github.com/mbriggs/grail/oauth/oauthtest"
)

func TestAgentProducts(t *testing.T) {
	db := requestDB(t)
	const origin = "https://shop.example"
	t.Setenv("OAUTH_ISSUER", origin)
	ada, err := domain.CreateUser(t.Context(), db, "ada@example.org", "secret phrase")
	if err != nil {
		t.Fatal(err)
	}
	product, err := domain.Products.Create(t.Context(), db, domain.Products.Name.Set("Kettle"))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := controllers.NewOAuth(db, origin, memory.NewCounters(1))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ref := mcp.IDRef("product", product.ID)
	reader := mcptest.Connect(t, handler, agents.Path, oauthtest.Token(t, tokens, db, agents.Path, ada.ID, "products.read"))
	if slices.Contains(reader.Tools(), "rename_product") {
		t.Error("offered a change to an agent that can only read")
	}
	agent := mcptest.Connect(t, handler, agents.Path, oauthtest.Token(t, tokens, db, agents.Path, ada.ID, "products.read", "products.write"))
	if a := agent.Call("rename_product", map[string]any{"product": ref, "name": strings.Repeat("x", 21)}); a.Code != "invalid_params" {
		t.Error("took a name that is too long", a)
	}
	if a := agent.Call("rename_product", map[string]any{"product": ref, "name": "Teapot"}); a.Code != "" {
		t.Fatal(a)
	}
	if saved, err := domain.Products.Find(t.Context(), db, product.ID); err != nil || saved.Name != "Teapot" {
		t.Error(saved, err)
	}
}
`

func TestMCPGeneration(t *testing.T) {
	t.Parallel()
	app, read, _ := liveApp(t, []string{"g", "scaffold", "Product", "name:string", "--sqlite"}, []string{"g", "authentication", "--sqlite"}, []string{"g", "oauth", "--sqlite"}, []string{"g", "mcp", "--sqlite"}, []string{"db:prepare", "--sqlite", "shop.sqlite3"})
	for path, wants := range map[string][]string{
		oauthRoutesSource: {"return mountMCP(public, app, server)"},
		oauthController:   {"{Path: APIPath, Scopes: Scopes}, {Path: agents.Path, Scopes: agents.Scopes}"},
		workerQueues:      {"job.MaintenancePoll(oauth.Sweep(db))", "job.MaintenancePoll(mcp.Sweep(db))"},
	} {
		for _, want := range wants {
			if got := read(path); strings.Count(got, want) != 1 {
				t.Errorf("%s lacks %s\n%s", path, want, got)
			}
		}
	}
	if records := read("domain/records.gen.go"); strings.Contains(records, "Mcp") {
		t.Error("generated records for the package's table")
	}
	// The guide's example, for the shop's products.
	if err := os.WriteFile(app.path("web/agents/products.go"), []byte(agentProducts), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app.path("web/products_agent_test.go"), []byte(agentProductsTest), 0600); err != nil {
		t.Fatal(err)
	}
	source := read("web/agents/agents.go")
	for old, text := range map[string]string{
		"Default: true},\n": "Default: true},\n\t{Name: \"products.read\", Label: \"See products\"},\n\t{Name: \"products.write\", Label: \"Change products\"},\n",
		"}, accounts)":      "}, accounts, products)",
	} {
		if strings.Count(source, old) != 1 {
			t.Fatal(old, source)
		}
		source = strings.Replace(source, old, text, 1)
	}
	if err := os.WriteFile(app.path("web/agents/agents.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	// The OAuth tests name no resource, as an API client from before does.
	testApp(t, app)
	if err := app.run(t.Context(), []string{"g", "mcp", "--sqlite"}); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Error("replaced the application's files", err)
	}
}

func TestMCPPostgres(t *testing.T) {
	t.Parallel()
	dsn := testdb.Postgres(t).Config().ConnString()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": "", "DATABASE_URL": dsn, "GRAIL_APP_TEST_URL": dsn, "GRAIL_ENV": "development"}}
	root := sourceRoot(t, app.dir)
	if err := writeGoMod(root, "example.org/shop", "../.."); err != nil {
		t.Fatal(err)
	}
	if err := writeSkeleton(root, resource{Module: "example.org/shop"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"g", "authentication"}, {"g", "oauth"}, {"g", "mcp"}, {"db:prepare"}} {
		if err := app.run(t.Context(), args); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-v", "-run", "Agents|Connect", "./web")
	cmd.Dir, cmd.Env = app.dir, app.environ()
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestAgents") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestMCPRefusals(t *testing.T) {
	t.Parallel()
	app, _, _ := liveApp(t, []string{"g", "authentication", "--sqlite"})
	for want, args := range map[string][]string{"generate oauth first": {"g", "mcp", "--sqlite"}, "usage": {"g", "mcp", "--sqlite", "extra"}, "--sqlite": {"g", "mcp"}} {
		if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// A customized file stays as it is, and code that is there already isn't added twice.
func TestMCPEdits(t *testing.T) {
	t.Parallel()
	root := sourceRoot(t, t.TempDir())
	for _, dir := range []string{"web/controllers", "cmd/worker"} {
		if err := root.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, src := range map[string]string{
		oauthRoutesSource: "package web\n\nfunc mine() {}\n",
		oauthController:   "package controllers\n\n// Has agents.Path already.\n",
		workerQueues:      "package main\n\n// Has mcp.Sweep(db) already.\n",
	} {
		if err := root.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	update, notes, err := mcpEdits(root, "example.org/shop")
	if err != nil || len(update.edits) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "mountMCP") {
		t.Fatal(update.edits, notes, err)
	}
}
