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
		data := `{"records":[{"package":"stock","output":"internal/inventory/records.gen.go","tables":["products"]},` + extra + `]}`
		if err := shop.WriteFile("grail.json", []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"g", "scaffold", "Product", "sku:string:uniq", "category:references", "lock_version:integer"}
	for _, path := range []string{"internal/inventory/product", "web/controllers/products"} {
		config(`{"package":"other","output":"` + path + `/records.gen.go"}`)
		if err := app.run(t.Context(), args); err == nil || !strings.Contains(filepath.ToSlash(err.Error()), path) {
			t.Fatal(err)
		}
		if _, err := shop.Stat("db/migrate"); !os.IsNotExist(err) {
			t.Fatal("wrote a migration on a conflicting scaffold", err)
		}
	}
	config(`{"package":"catalog","output":"catalog/records.gen.go"}`)
	if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "category_id refers to categories") {
		t.Fatal("accepted a missing parent", err)
	}
	if _, err := shop.Stat("db/migrate"); !os.IsNotExist(err) {
		t.Fatal("wrote a migration for a missing parent", err)
	}
	if err := app.run(t.Context(), []string{"g", "model", "Category", "name:string"}); err != nil {
		t.Fatal(err)
	}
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
	expect("internal/inventory/product/input.go", "package product", "type Input struct", `domain "example.com/shop/internal/inventory"`, "model.Errors[domain.Product]", "in.apply(domain.Products.New())", "domain.Products.Save", `parent1 "example.com/shop/catalog"`, "parent1.Categories.Where(parent1.Categories.ID.Eq(in.CategoryID)).ForKeyShare().Exists")
	expect("web/controllers/products/products_controller.go", "package products", "type ProductsController struct", `"example.com/shop/internal/inventory/product"`, "web.RecordForm[domain.Product, product.Input]", "in.Save(ctx, c.DB, id, version)")
	expect("web/resources.go", `"example.com/shop/web/controllers/products"`, "products.Actions(app, pathProducts)")
	t.Run("package names", compactPackageNames)
	t.Run("route imports", compactRouteImports)
}

func compactPackageNames(t *testing.T) {
	for name, want := range map[string]string{
		"Product": "product", "OrderItem": "orderitem", "Type": "typeinput",
		"Main": "maininput", "Context": "contextinput", "Nil": "nilinput",
		"Parent1": "parent1input", "Parent2Child": "parent2child", "Vendor": "vendorinput",
	} {
		if got := (resource{Model: name}).InputPackage(); got != want {
			t.Errorf("package for %s = %s, want %s", name, got, want)
		}
	}
}

func compactRouteImports(t *testing.T) {
	const source = `package web
import (
	app "github.com/mbriggs/grail/web"
	"example.com/shop/products"
	catalog "example.com/shop/web/controllers/collections"
)
func Routes(db DB) {
	mux := products.NewMux()
	offers := mux
	// grail:resources
	serve(offers)
}`
	src := []byte(source)
	for _, tc := range []struct{ table, name, qualifier string }{
		{"products", "Products", "productsactions"},
		{"collections", "Collections", "catalog"},
		{"offers", "Offers", "offersactions"},
		{"orders", "Orders", "orders"},
	} {
		r := resource{Module: "example.com/shop", Controller: tc.name, Table: tc.table}
		b, err := r.addRoute(src)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(b, []byte("app.NewRoutes(mux).Resources(path"+tc.name+", \"id\", "+tc.qualifier+".Actions(")) ||
			bytes.Count(b, []byte(`"example.com/shop/web/controllers/`+tc.table+`"`)) != 1 ||
			bytes.Count(b, []byte("import ")) != 1 {
			t.Fatalf("unexpected registration for %s:\n%s", tc.table, b)
		}
		src = b
	}
}
