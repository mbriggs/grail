package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/migrate"
)

func TestScaffoldPreflight(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GRAIL_SQLITE_PATH", "")
	for _, config := range []string{"{", `{"records":[{"package":"accounts","output":"accounts/records.gen.go","tables":["users"]}]}`} {
		if err := os.WriteFile("grail.json", []byte(config), 0644); err != nil {
			t.Fatal(err)
		}
		if err := run(t.Context(), []string{"g", "scaffold", "Product", "name:string"}); err == nil {
			t.Fatal("accepted invalid ownership")
		}
		if _, err := os.Stat("db"); !os.IsNotExist(err) {
			t.Fatalf("failed scaffold touched migrations: %v", err)
		}
	}
}

func TestScaffold(t *testing.T) {
	t.Run("default", func(t *testing.T) { testScaffold(t, false) })
	t.Run("split", func(t *testing.T) { testScaffold(t, true) })
}

func testScaffold(t *testing.T, split bool) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	goCmd := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, "go", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	goCmd("mod", "init", "example.com/shop")
	goCmd("mod", "edit", "-replace=grail="+root, "-require=grail@v0.0.0")
	dir := "domain"
	if split {
		dir = "internal/stock"
		check(os.WriteFile("grail.json", []byte(`{"records":[{"package":"inventory","output":"internal/stock/records.gen.go","tables":["products"]},{"package":"identity","output":"identity/records.gen.go"}]}`), 0644))
	}

	for _, field := range []string{"id", "save", "count:integer:uniq", "created_at", "age:decimal", "a/b"} {
		if run(ctx, []string{"g", "scaffold", "Product", field}) == nil {
			t.Fatal(field)
		}
	}
	args := []string{"g", "scaffold", "Product", "name:string", "inventory_count:integer"}
	check(run(ctx, args))
	file := filepath.Join(dir, "product.go")
	b, err := os.ReadFile(file)
	check(err)
	edited := strings.Replace(string(b), "return errs", `if in.InventoryCount < 0 {
 errs.Add(Products.InventoryCount, "Stock cannot be negative.")
 }
 return errs`, 1)
	check(os.WriteFile(file, []byte(edited), 0644))
	if run(ctx, args) == nil {
		t.Fatal("duplicate scaffold succeeded")
	}
	check(run(ctx, []string{"g", "scaffold", "Person", "email", "count:integer"}))
	b, err = os.ReadFile(file)
	check(err)
	if string(b) != edited {
		t.Fatal("overwrote product")
	}
	paths, err := filepath.Glob("db/migrate/*.sql")
	check(err)
	if len(paths) != 2 {
		t.Fatal(paths)
	}
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL to migrate and exercise the generated application")
	}
	admin, err := pgx.Connect(ctx, raw)
	check(err)
	defer admin.Close(context.Background())
	u, err := url.Parse(raw)
	check(err)
	name := fmt.Sprintf("scaffold_%d", time.Now().UnixNano())
	u.Path = "/" + name
	t.Setenv("DATABASE_URL", u.String())
	t.Setenv("GRAIL_ENV", "development")
	check(run(ctx, []string{"db:create"}))
	defer func() { _, err := admin.Exec(context.Background(), "DROP DATABASE "+name); check(err) }()
	_, err = migrate.Create("db/migrate", "add_person_to_products", "ALTER TABLE products ADD COLUMN person_id bigint REFERENCES people(id);", "ALTER TABLE products DROP COLUMN person_id;")
	check(err)
	check(run(ctx, []string{"db:migrate"}))
	check(run(ctx, []string{"db:generate", "--check"}))
	if split {
		check(os.WriteFile("internal/stock/stock.go", []byte("package inventory\nfunc (p Product) Owned() bool {return p.PersonID!=nil}\n"), 0644))
		check(os.WriteFile("ownership_test.go", []byte(ownershipTest), 0644))
	}
	goCmd("mod", "tidy")
	t.Setenv("GRAIL_APP_TEST_URL", u.String())
	goCmd("test", "-count=1", "./...")
	b, err = os.ReadFile(file)
	check(err)
	if !strings.Contains(string(b), "Stock cannot be negative.") {
		t.Fatal("lost model changes")
	}
}

const ownershipTest = `package main

import (
 "os"
 "testing"

 "example.com/shop/identity"
 "example.com/shop/internal/stock"
 "github.com/jackc/pgx/v5"
)

func TestOwnership(t *testing.T) {
 ctx:=t.Context()
 db,err:=pgx.Connect(ctx,os.Getenv("GRAIL_APP_TEST_URL"))
 if err!=nil{t.Fatal(err)}
 defer db.Close(ctx)
 tx,err:=db.Begin(ctx)
 if err!=nil{t.Fatal(err)}
 defer tx.Rollback(ctx)
 owner,err:=(identity.PersonInput{Email:"dev@example.org"}).Save(ctx,tx,0)
 if err!=nil{t.Fatal(err)}
 p,err:=inventory.CreateProduct(ctx,tx,inventory.Products.PersonID.Set(owner.ID),inventory.Products.Name.Set("Tea"),inventory.Products.InventoryCount.Set(3))
 if err!=nil{t.Fatal(err)}
 if !p.Owned(){t.Fatal("missing foreign key")}
 got,err:=identity.FindPerson(ctx,tx,*p.PersonID)
 if err!=nil||got.Email!="dev@example.org"{t.Fatal(got,err)}
}
`
