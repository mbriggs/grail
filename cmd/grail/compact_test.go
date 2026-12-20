package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompactScaffold(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	writeTestModule(t, dir, "example.com/shop", root)
	shop := sourceRoot(t, dir)
	app := cli{dir: dir, env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
	config := func(extra string) {
		t.Helper()
		data := `{"records":[{"package":"stock","output":"internal/inventory/records.gen.go","compact":true,"tables":["products"]},` + extra + `]}`
		if err := shop.WriteFile("grail.json", []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	config(`{"package":"other","output":"internal/inventory/inputs/records.gen.go"}`)
	args := []string{"g", "scaffold", "Product", "sku:string:uniq", "category:references", "lock_version:integer"}
	if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "internal/inventory/inputs") {
		t.Fatal(err)
	}
	if _, err := shop.Stat("db/migrate"); !os.IsNotExist(err) {
		t.Fatal("wrote a migration on a conflicting scaffold", err)
	}
	config(`{"package":"catalog","output":"catalog/records.gen.go"}`)
	if err := app.run(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	expect := func(name string, parts ...string) {
		t.Helper()
		b, err := shop.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range parts {
			if !bytes.Contains(b, []byte(part)) {
				t.Fatalf("%s missing %q\n%s", name, part, b)
			}
		}
	}
	expect("internal/inventory/inputs/product.go", "package inputs", `domain "example.com/shop/internal/inventory"`, "model.Errors[domain.Product]", "domain.Products.Create", "domain.Products.Save")
	expect("web/controllers/products_controller.go", `"example.com/shop/internal/inventory/inputs"`, "web.RecordForm[domain.Product, inputs.ProductInput]", `"example.com/shop/catalog"`)
}
