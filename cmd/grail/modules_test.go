package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInModule(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir()}
	const domain = `{"package":"domain","output":"domain/records.gen.go"}`
	for _, tc := range []struct{ name, config, dir, want, refused string }{
		{"new", `{"records":[` + domain + `]}`, "billing", `{"records":[` + domain + ",\n    " + `{"package": "billing", "output": "billing/records.gen.go", "associations": true, "tables": ["invoices"]}]}`, ""},
		{"nested", `{"records": [` + "\n  " + domain + "\n]}\n", "internal/billing", `{"records": [` + "\n  " + domain + ",\n    " + `{"package": "billing", "output": "internal/billing/records.gen.go", "associations": true, "tables": ["invoices"]}` + "\n]}\n", ""},
		{"listed", `{ "records":[{"tables":[ "plans" ], "package":"money","output":"billing/rows.gen.go"}], "sql_only":["events"]}`, "billing", `{ "records":[{"tables":[ "plans", "invoices" ], "package":"money","output":"billing/rows.gen.go"}], "sql_only":["events"]}`, ""},
		{"rest", `{"records":[` + domain + `]}`, "domain", "", ""},
		{"already", `{"records":[{"package":"billing","output":"billing/records.gen.go","tables":["invoices"]}]}`, "billing", "", ""},
		{"elsewhere", `{"records":[{"package":"sales","output":"sales/records.gen.go","tables":["invoices"]}]}`, "billing", "", "already gives invoices"},
		{"SQL only", `{"sql_only":["invoices"],"records":[` + domain + `]}`, "billing", "", "sql_only"},
		{"queries only", `{"records":[` + domain + `,{"package":"reports","output":"reports/queries.gen.go","tables":[]}]}`, "reports", "", "owns no tables"},
		{"no file", "", "billing", "{\n  \"records\": [\n    {\"package\": \"domain\", \"output\": \"domain/records.gen.go\"},\n    {\"package\": \"billing\", \"output\": \"billing/records.gen.go\", \"associations\": true, \"tables\": [\"invoices\"]}\n  ]\n}\n", ""},
		{"no file, default", "", "domain", "", ""},
		{"web", "", "web/billing", "", "isn't a place"},
		{"outside", "", "../billing", "", "takes the folder"},
		{"here", "", ".", "", "takes the folder"},
		{"not a name", "", "Billing-2", "", "takes the folder"},
		{"keyword", "", "internal/type", "", "takes the folder"},
		{"variable", "", "record", "", "isn't a place"},
		{"boot", "", "internal/boot", "", "isn't a place"},
		{"test data", "", "billing/testdata/x", "", "isn't a place"},
		{"listed under an odd name", `{"records":[{"package":"money","output":"Billing-2/rows.gen.go","tables":["plans"]}]}`, "Billing-2", `{"records":[{"package":"money","output":"Billing-2/rows.gen.go","tables":["plans", "invoices"]}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := app.path(packagesPath)
			if tc.config == "" {
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, edit, err := app.inModule(tc.dir, "invoices", app.path("db/migrate"))
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(editedText(edit), ""); got != tc.want {
				t.Errorf("got %s\nwant %s", got, tc.want)
			}
			i, err := cfg.owner("invoices")
			if err != nil || filepath.ToSlash(filepath.Dir(cfg.Records[i].Output)) != tc.dir {
				t.Fatal(i, err)
			}
		})
	}
}

func editedText(edit *sourceEdit) []string {
	if edit == nil {
		return nil
	}
	return []string{string(edit.after)}
}

// A generator that fails leaves grail.json as it was.
func TestModuleRollback(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir()}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	writeTestModule(t, app.dir, "example.com/shop", root)
	config := []byte(`{"records":[{"package":"domain","output":"domain/records.gen.go"}]}`)
	if err := os.WriteFile(app.path(packagesPath), config, 0600); err != nil {
		t.Fatal(err)
	}
	// The migration can't be written below a file.
	if err := os.WriteFile(app.path("db"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"g", "model", "--in", "billing", "Invoice", "number:string"},
		{"g", "scaffold", "--in", "billing", "Invoice", "number:string"},
		{"g", "scaffold", "--in", "billing", "Invoice", "number:nonsense"},
		{"g", "scaffold", "billing/Invoice", "number:string"},
		{"g", "model", "billing/Invoice", "number:string"},
		{"g", "scaffold", "--under", "product", "billing/Invoice", "number:string"},
		{"g", "model", "--in", "billing", "JoinTablePostsTags", "posts", "tags"},
		{"g", "model", "--in"},
	} {
		if err := app.run(t.Context(), args); err == nil {
			t.Fatal("accepted", args)
		}
		if got, err := os.ReadFile(app.path(packagesPath)); err != nil || !bytes.Equal(got, config) {
			t.Fatalf("%v left %s, %v", args, got, err)
		}
		if _, err := os.Stat(app.path("billing")); !os.IsNotExist(err) {
			t.Fatal(args, err)
		}
	}
}

func TestNameModules(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, body, want string }{
		{"both", "var _ domain.A; var _ parent1.B", `import "x/billing"; import "x/catalog"; var _ billing.A; var _ catalog.B`},
		{"taken", "var catalog, _ = domain.A, parent1.B", `import "x/billing"; import parent1 "x/catalog"; var catalog, _ = billing.A, parent1.B`},
		{"fields", "type T struct { domain parent1.B }; func (t T) F() domain.A { return t.domain.A }", `import "x/billing"; import "x/catalog"; type T struct{ domain catalog.B } func (t T) F() billing.A { return t.domain.A }`},
		{"shadowed", "func f(domain struct{ A int }) int { return domain.A }; var _ parent1.B", `import domain "x/billing"; import "x/catalog"; func f(domain struct{ A int }) int { return domain.A } var _ catalog.B`},
		{"selectors", "var _ = domain.X.catalog.domain", `import "x/billing"; import "x/catalog"; var _ = billing.X.catalog.domain`},
	} {
		src := "package p\n" + `import domain "x/billing"; import parent1 "x/catalog"; ` + tc.body
		got, err := nameModules([]byte(src), map[string]string{"domain": "billing", "parent1": "catalog"})
		if err != nil {
			t.Fatal(err)
		}
		flat := strings.Join(strings.Fields(string(got)), " ")
		want := strings.ReplaceAll("package p "+tc.want, ";", "")
		if flat != want {
			t.Errorf("%s: got %s\nwant %s", tc.name, flat, want)
		}
	}
	// Two modules can have folders with one name.
	got, err := nameModules([]byte("package p\n"+`import domain "x/a/billing"; import parent1 "x/b/billing"; var _, _ = domain.A, parent1.B`), map[string]string{"domain": "billing", "parent1": "billing"})
	if err != nil || !bytes.Contains(got, []byte("domain.A, parent1.B")) {
		t.Fatalf("%s %v", got, err)
	}
}

func TestModuleTakesPackageName(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir()}
	if err := os.Mkdir(app.path("billing"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app.path("billing/money.go"), []byte("package money\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := app.inModule("billing", "invoices", app.path("db/migrate"))
	if err != nil || cfg.Records[1].Package != "money" {
		t.Fatal(cfg.Records, err)
	}
}

// Publishing can fail after grail.json is written, and someone may edit the file meanwhile.
func TestModuleUndo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := sourceRoot(t, dir)
	after := []byte("{}")
	for _, before := range [][]byte{nil, []byte("{ }")} {
		if before != nil {
			if err := root.WriteFile(packagesPath, before, 0600); err != nil {
				t.Fatal(err)
			}
		}
		edit := sourceEdit{path: packagesPath, before: before, after: after}
		// The second edit expects a file that isn't there.
		missing := sourceEdit{path: "web/resources.go", before: []byte("x"), after: after}
		if err := (scaffoldUpdate{edits: []sourceEdit{edit, missing}}).publish(root); err == nil {
			t.Fatal("published")
		}
		got, err := root.ReadFile(packagesPath)
		if os.IsNotExist(err) != (before == nil) || !bytes.Equal(got, before) {
			t.Fatalf("left %q, %v", got, err)
		}
	}
	edit := sourceEdit{path: packagesPath, before: nil, after: after}
	for _, theirs := range []string{"", "edited"} {
		if err := root.WriteFile(packagesPath, []byte(theirs), 0600); err != nil {
			t.Fatal(err)
		}
		if edit.replace(root, nil, after) == nil || edit.replace(root, after, nil) == nil {
			t.Fatal("replaced someone's file")
		}
		if got, err := root.ReadFile(packagesPath); err != nil || string(got) != theirs {
			t.Fatalf("left %q, %v", got, err)
		}
	}
}

func TestModuleNewTable(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir()}
	migrations := app.path("db/migrate")
	if err := os.MkdirAll(migrations, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(migrations, "20270101000000_initial.sql"), []byte("CREATE TABLE invoices (id bigint);\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.inModule("billing", "invoices", migrations); err == nil || !strings.Contains(err.Error(), "invoices already") {
		t.Fatal(err)
	}
	if _, _, err := app.inModule("billing", "payments", migrations); err != nil {
		t.Fatal(err)
	}
}

// A file beside the new one may use the module's name.
func TestModuleNameTaken(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir()}
	if err := os.MkdirAll(app.path("billing/invoice"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(app.path("web"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app.path("billing/invoice/rules.go"), []byte("package invoice\n\nvar billing = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// These are other packages than the new test's and the new input's.
	if err := os.WriteFile(app.path("web/views.go"), []byte("package web\n\nvar catalog = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app.path("billing/invoice/rules_test.go"), []byte("package invoice_test\n\nvar catalog = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r := resource{Modules: map[string]string{"domain": "billing", "parent0": "catalog"}}
	if err := app.keepAliases(&r, "billing/invoice/input.go", "web/controllers/invoices/invoices_controller.go"); err != nil {
		t.Fatal(err)
	}
	if len(r.Modules) != 1 || r.Modules["parent0"] != "catalog" {
		t.Fatal(r.Modules)
	}
	if err := os.WriteFile(app.path("web/helpers_test.go"), []byte("package web_test\n\nfunc catalog() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.keepAliases(&r); err != nil || len(r.Modules) != 0 {
		t.Fatal(r.Modules, err)
	}
}
