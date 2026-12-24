package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestNestedArguments(t *testing.T) {
	t.Parallel()
	want := []string{"product:references", "body:text"}
	for _, args := range [][]string{{"--under", "product", "Review", "body:text"}, {"Review", "--under", "Products", "body:text"}, {"Review", "body:text", "--under", "Product"}, {"Review", "--under=product", "body:text"}} {
		name, parent, fields, err := scaffoldArgs(args)
		if err != nil || name != "Review" || parent != "product" || !slices.Equal(fields, want) {
			t.Error(args, name, parent, fields, err)
		}
	}
	for _, args := range [][]string{{"Review", "body:text", "--under"}, {"Review", "--under", "--sqlite"}, {"--under", "product"}, {"Review", "body:text", "--under="}} {
		if _, _, _, err := scaffoldArgs(args); err == nil {
			t.Error("accepted", args)
		}
	}
}

func TestNestedScaffold(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
	if err := os.WriteFile(app.path("go.mod"), []byte("module example.com/shop\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(want string, args ...string) {
		t.Helper()
		err := app.run(t.Context(), append([]string{"g", "scaffold"}, args...))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("%v: got %v, want %q", args, err, want)
		}
	}
	run("no migration creates that table", "Review", "body:text", "--under", "product")
	run("", "Request", "name:string")
	run("", "Product", "name:string")
	run("an editable field besides the parent", "Review", "--under", "product")
	run("an editable field besides the parent", "Review", "lock_version:integer", "--under", "product")
	run("", "Review", "request:references", "body:text", "--under", "product")
	// These must not hide the controller's own Request or clash with Go.
	run("", "Reply", "body:text", "--under", "request")
	run("", "Type", "name:string")
	run("", "Part", "name:string", "--under", "type")
	read := func(path string, parts ...string) {
		t.Helper()
		src, err := os.ReadFile(app.path(path))
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range parts {
			if !strings.Contains(string(src), part) {
				t.Errorf("%s: missing %s", path, part)
			}
		}
	}
	read("web/controllers/replies/replies_controller.go", "request domain.Request", "c.request.ID")
	read("web/controllers/parts/parts_controller.go", "typeRecord domain.Type", "c.typeRecord.ID")
	read("web/resources.go", `.Scope("products/{product_id}").Resources("reviews", "id", reviews.Actions(`)
	read("web/reviews_test.go", `values.Set("review[request_id]", "invalid")`)
	read("domain/review/input.go", "ProductID int64", `form:"request_id"`, "domain.Reviews.ProductID.Eq(in.ProductID)")
}

// checkNestedAccess runs after authentication, so the sign-in check has to come
// before the product is loaded. A question also has to stay out of reach through
// another product.
func checkNestedAccess(edit func(string, string, string)) {
	const file = "web/questions_test.go"
	edit(file, `"strconv"`, `"strconv"
 "strings"`)
	edit(file, `client.Get("/products/9223372036854775807/questions", 404)`, `client.Get("/products/9223372036854775807/questions", 404)
 webtest.New(t, handler, "http://shop.example").Get("/products/9223372036854775807/questions", 302)`)
	edit(file, `editPage := client.Get(path+"/edit", 200)`, `other, err := domain.Products.Save(t.Context(), db, domain.Products.New())
 if err != nil { t.Fatal(err) }
 stray := "/products/" + strconv.FormatInt(other.ID, 10) + "/questions"
 if strings.Contains(client.Get(stray, 200).Body.String(), values.Get("question[title]")) { t.Fatal("listed another product's question") }
 stray += strings.TrimPrefix(path, base)
 client.Get(stray, 404)
 client.Get(stray+"/edit", 404)
 post(stray, url.Values{"_method": {"PATCH"}, "version": {"0"}, "question[title]": {"Stolen"}}, 404)
 post(stray, url.Values{"_method": {"DELETE"}, "version": {"0"}}, 409)
 // The form cannot move it either.
 post(path, url.Values{"_method": {"PATCH"}, "version": {"0"}, "question[title]": values["question[title]"], "question[product_id]": {strconv.FormatInt(other.ID, 10)}}, 303)
 client.Get(path, 200)
 editPage := client.Get(path+"/edit", 200)`)
}
