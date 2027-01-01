package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
)

func TestCompactSkeleton(t *testing.T) {
	t.Parallel()
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			dir := t.TempDir()
			root := sourceRoot(t, dir)
			app := resource{Module: "example.org/shop", SQLite: backend == "sqlite"}
			if err := writeSkeleton(root, app); err != nil {
				t.Fatal(err)
			}
			settings, err := (cli{dir: dir}).readPackages()
			if err != nil || len(settings.Records) != 1 {
				t.Fatal(settings, err)
			}
			domain := settings.Records[0]
			if domain.Package != "domain" || domain.Output != "domain/records.gen.go" {
				t.Fatalf("unexpected compact records configuration: %+v", domain)
			}
			config, err := root.ReadFile(".golangci.yml")
			if err != nil {
				t.Fatal(err)
			}
			for _, rule := range []string{"rowserrcheck", "gosec", "forbidigo", "DefaultClient", "StructByPos"} {
				if !bytes.Contains(config, []byte(rule)) {
					t.Errorf("starter missing %s", rule)
				}
			}
			wrapper, err := root.ReadFile("bin/grail")
			if err != nil || bytes.Contains(wrapper, []byte(" --sqlite ")) != app.SQLite || bytes.Contains(wrapper, []byte("unset GRAIL_SQLITE_PATH")) == app.SQLite {
				t.Fatalf("unexpected launcher %q (%v)", wrapper, err)
			}
		})
	}
	// Each destination must be writable before the staging tree can be published.
	for _, path := range []string{"grail.json", "web", "web/resources.go", "internal/testapp/database.go", "main.go", "bin/grail", "db/migrate/.keep", ".gitignore", ".golangci.yml", "AGENTS.md"} {
		t.Run("blocked/"+path, func(t *testing.T) {
			root := sourceRoot(t, t.TempDir())
			if path == "web" {
				if err := root.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			} else if err := root.MkdirAll(path, 0700); err != nil {
				t.Fatal(err)
			}
			err := writeSkeleton(root, resource{Module: "example.org/shop"})
			if err == nil || !strings.Contains(filepath.ToSlash(err.Error()), path) {
				t.Fatalf("expected a conflict at %s, got %v", path, err)
			}
		})
	}
}

// A request test must name the command to run after a new migration.
func checkPendingMigrations(t *testing.T, app string, env []string) {
	t.Helper()
	// Neither database has applied this file.
	path := filepath.Join(app, "db/migrate/20000101000000_unapplied.sql")
	if err := os.WriteFile(path, []byte("SELECT 1;\n---- create above / drop below ----\nSELECT 1;\n"), 0600); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
	}()
	cmd := shopCommand(t, "go", "test", "-count=1", "-run=^TestProducts$", "./web")
	cmd.Dir, cmd.Env = app, env
	out, err := cmd.CombinedOutput()
	if err == nil || !bytes.Contains(out, []byte(`DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare`)) {
		t.Fatalf("tests with a pending migration: %v\n%s", err, out)
	}
}

func TestNewApp(t *testing.T) {
	t.Parallel()
	checkNewApp(t, false)
}

// Sign in, edit people and reset a password in a browser as well.
func TestBrowserNewApp(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Parallel()
	checkNewApp(t, true)
}

func checkNewApp(t *testing.T, browser bool) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()
			app := filepath.Join(t.TempDir(), "my shop")
			args := []string{"new", "--source", root, "--module", "example.com/shop"}
			goflags := shopFlags("example.com/shop")
			if raceEnabled {
				goflags += " -race"
			}
			env := append(os.Environ(), "GOFLAGS="+goflags, "GRAIL_ROOT="+root, "GOWORK=off", "GRAIL_ENV=development", "SHOP_IMPORT_KEY=demo-import-key")
			if backend == "sqlite" {
				args = append(args, "--sqlite")
				env = append(env, "GRAIL_SQLITE_PATH=", "DATABASE_URL=invalid")
			} else {
				db := testdb.Postgres(t)
				conn := db.Config().ConnString()
				env = append(env, "DATABASE_URL="+conn, "GRAIL_APP_TEST_URL="+conn, "GRAIL_SQLITE_PATH=unrelated.sqlite3")
			}
			if err := run(t.Context(), append(args, app)); err != nil {
				t.Fatal(err)
			}
			shop := sourceRoot(t, app)
			command := func(name string, args ...string) []byte {
				t.Helper()
				cmd := shopCommand(t, name, args...)
				cmd.Dir = app
				cmd.Env = env
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%s %v: %v\n%s", name, args, err, out)
				}
				return out
			}
			const bin = "bin/grail"
			appEnv := map[string]string{
				"GRAIL_ROOT": root,
				"GOWORK":     "off",
				"GRAIL_ENV":  "development",
			}
			if backend == "sqlite" {
				appEnv["GRAIL_SQLITE_PATH"] = "db/development.sqlite3"
				appEnv["DATABASE_URL"] = "invalid"
			} else {
				appEnv["GRAIL_SQLITE_PATH"] = ""
				for _, kv := range env {
					if v, ok := strings.CutPrefix(kv, "DATABASE_URL="); ok {
						appEnv["DATABASE_URL"] = v
					}
				}
			}
			appCLI := cli{dir: app, env: appEnv}
			inApp := func(args ...string) {
				t.Helper()
				if err := appCLI.run(t.Context(), args); err != nil {
					t.Fatalf("grail %v: %v", args, err)
				}
			}
			subTest := []string{"test", "-v", "-count=1", "-shuffle=on", "./..."}
			testShop := func() []byte {
				t.Helper()
				out := command("go", subTest...)
				if bytes.Contains(out, []byte("--- SKIP:")) {
					t.Fatalf("generated shop skipped a test:\n%s", out)
				}
				return out
			}
			testShop()
			inApp("g", "scaffold", "Product", "name:string", "inventory_count:integer")
			command(bin, "fmt", "--check", ".")
			command(bin, "db:prepare")
			if backend == "postgres" {
				checkPendingMigrations(t, app, env)
			}
			command(bin, "lint", ".")
			if backend == "sqlite" {
				command(bin, "db:backup", "shop copy.sqlite3")
				command(bin, "db:check", "--sqlite", "shop copy.sqlite3")
			}
			edit := func(file, from, to string) {
				t.Helper()
				data, err := shop.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(data), from) {
					t.Fatalf("missing %q in %s", from, file)
				}
				if err := shop.WriteFile(file, []byte(strings.Replace(string(data), from, to, 1)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			adapter := "github.com/mbriggs/grail/record/pg"
			if backend == "sqlite" {
				adapter = "github.com/mbriggs/grail/record/sqlite"
			}
			copySource := func(name, dest string) {
				t.Helper()
				probe, err := readSource("testdata", name+".go")
				if err != nil {
					t.Fatal(err)
				}
				probe = bytes.ReplaceAll(probe, []byte(`adapter "github.com/mbriggs/grail/record/pg"`), []byte(`adapter "`+adapter+`"`))
				if err := shop.WriteFile(filepath.Join("web", dest), probe, 0600); err != nil {
					t.Fatal(err)
				}
			}
			copySource("access", "access_test.go")
			checkGuest := func() {
				t.Helper()
				args := append([]string{}, subTest[:len(subTest)-1]...)
				out := command("go", append(args, "-run", "^TestCatalogAccess$", "./web")...)
				if !bytes.Contains(out, []byte("--- PASS: TestCatalogAccess (")) {
					t.Fatalf("guest check missing: %s", out)
				}
			}
			checkGuest()
			// Extend the existing resource before later generators edit this file.
			edit("web/resources.go", "web.NewRoutes(mux).Resources(pathProducts", "products := web.NewRoutes(mux).Resources(pathProducts")
			edit("web/resources.go", "// grail:resources", `
 products.Resources("reviews","review",web.Actions{Show:func(w http.ResponseWriter,r *http.Request){
    w.Write([]byte(r.PathValue("id")+"/"+r.PathValue("review")))
 }})
 products.Member("GET","stock",func(w http.ResponseWriter,r *http.Request){
    w.Write([]byte(r.PathValue("id")))
 })
 // grail:resources`)
			// Scaffold and authentication generators must leave the application's
			// routing and middleware choices untouched, including formatting.
			edit("web/routes.go", "return web.App{", `public.HandleFunc("POST /webhook",func(w http.ResponseWriter,r *http.Request){
    if r.Header.Get("Authorization")!="Bearer shop-hook"{ w.WriteHeader(401);return }
    w.WriteHeader(204)
 })
 api:=http.NewServeMux()
 api.HandleFunc("GET /ping",func(w http.ResponseWriter,r *http.Request){w.WriteHeader(204)})
 return web.App{API:api,`)
			userRoutes, readRoutesErr := shop.ReadFile("web/routes.go")
			if readRoutesErr != nil {
				t.Fatal(readRoutesErr)
			}
			edit("web/products_test.go", "import (", `import (
 "os"
 "strings"`)
			edit("web/products_test.go", "db := requestDB(t)", `ctx:=t.Context()
 db := requestDB(t)`)
			customizeProductFields(edit)
			enrichProductShow(edit)
			addStockCard(t, app, edit)
			edit("domain/product/input.go", "return errs", `if in.InventoryCount < 0 { errs.Add(domain.Products.InventoryCount, "Cannot have negative stock.") }
 return errs`)
			edit("web/controllers/products/products_controller.go", "import (", `import (
 "net/http"`)
			edit("web/controllers/products/products_controller.go", "return c.save(ctx, 0)", `response, err := c.save(ctx, 0)
 if err != nil { return nil, err }
 return func(w http.ResponseWriter) error {
    w.Header().Set("Cache-Control", "private, no-store")
    return response(w)
 }, nil`)
			const controller = "web/controllers/products/products_controller.go"
			edited, err := shop.ReadFile(controller)
			if err != nil {
				t.Fatal(err)
			}
			edit("web/products_test.go", `path := post(base, values, 303)`, `if !strings.Contains(post(base,url.Values{"product[name]":{"Cup"},"product[inventory_count]":{"-1"}},422).Body.String(),"Cannot have negative stock.") { t.Fatal("custom validation missing") }
 for _, raw := range [][]string{{"2","3"},{"7<bad>"},{}} {
    rejected:=post(base,url.Values{"product[name]":{"Cup"},"product[inventory_count]":raw},422).Body.String()
    if !strings.Contains(rejected,"product-inventory_count-error"){t.Fatal("missing field error",rejected)}
    if !strings.Contains(rejected,"value=\"Cup\"") {t.Fatal("lost valid name",rejected)}
    if len(raw)==1 && !strings.Contains(rejected,"7&lt;bad&gt;"){t.Fatal("lost rejected count",rejected)}
    if len(raw)==2 && !strings.Contains(rejected,"Submit only one value."){t.Fatal("missing duplicate error",rejected)}
 }
 path := post(base, values, 303)`)
			inApp("generate", "scaffold", "Person", "active:boolean", "email:string", "delivery_on:date", "bio:text", "lock_version:integer")
			inApp("generate", "scaffold", "Review", "product:references", "body:text")
			inApp("generate", "scaffold", "Offer", "sku:string:uniq", "quantity:bigint:index", "rate:float", "lock_version:integer")
			edit("web/offers_test.go", `editPage := client.Get(path+"/edit", 200)`, `editPage:=client.Get(path+"/edit",200)
 values.Set("offer[sku]","Other")
 values.Set("offer[quantity]","4294967296")
 other:=post(base,values,303).Header().Get("Location")
 webtest.AssertText(t,client.Get(other,200),"4294967296")
 values.Set("_method","PATCH")
 values.Set("version","0")
 webtest.AssertText(t,post(path,values,422),"SKU is already in use.")
 webtest.AssertText(t,client.Get(path,200),"Example")
 values.Set("offer[quantity]","7")
 values.Set("offer[sku]","Example")`)
			copySource("outer_save", "outer_save_test.go")
			inApp("generate", "scaffold", "Charge", "total:decimal:uniq", "reference:uuid:uniq", "lock_version:integer")
			edit("web/charges_test.go", `path := post(base, values, 303)`, `
 const amount="9007199254740993.01234567890123456789"
 const uuid="10ac3268-a6ab-4d35-bd42-8bbc09d2e68f"
 values.Set("charge[total]","4.2e50000000")
 values.Set("charge[reference]","<bad>")
 rejected:=post(base,values,422)
 webtest.AssertValue(t,rejected,"charge[reference]","<bad>")
 webtest.AssertText(t,rejected,"Enter a decimal number without an exponent.")
 values.Set("charge[total]",amount+"00")
 values.Set("charge[reference]","10AC3268-A6AB-4D35-BD42-8BBC09D2E68F")
 path := post(base, values, 303)`)
			edit("web/charges_test.go", `editPage := client.Get(path+"/edit", 200)`, `
 editPage:=client.Get(path+"/edit",200)
 webtest.AssertValue(t,editPage,"charge[total]",amount)
 webtest.AssertValue(t,editPage,"charge[reference]",uuid)
 webtest.AssertText(t,client.Get(path,200),amount)
 values.Set("charge[total]","1.20")
 values.Set("charge[reference]",uuid)
 webtest.AssertText(t,post(base,values,422),"Reference is already in use.")
 values.Set("charge[reference]","00000000-0000-4000-8000-000000000001")
 post(base,values,303)
 values.Set("charge[reference]","00000000-0000-4000-8000-000000000002")
 values.Set("charge[total]","1.2")
 webtest.AssertText(t,post(base,values,422),"Total is already in use.")
 values.Set("charge[total]",amount)
 values.Set("charge[reference]",uuid)`)
			// Later generators and the browser flow must work with Turbo installed.
			if routes, err := shop.ReadFile("web/routes.go"); err != nil || !bytes.Equal(routes, userRoutes) {
				t.Fatal("scaffolds modified application routes", err)
			}
			inApp("generate", "javascript")
			if userRoutes, readRoutesErr = shop.ReadFile("web/routes.go"); readRoutesErr != nil || !bytes.Contains(userRoutes, []byte("\"/assets/\"")) {
				t.Fatal("scripts are still blocked", readRoutesErr)
			}
			inApp("generate", "stimulus", "admin/stock_level")
			edit("web/assets/controllers/admin/stock_level_controller.js", "connect() {", "connect() {\n    this.element.textContent = \"connected\"")
			inApp("generate", "scaffold", "Appointment", "starts_at:datetime", "expires_at:timestamp", "lock_version:integer")
			fraction := "123456789"
			if backend == "postgres" {
				fraction = "123456"
				edit("web/appointments_test.go", `path := post(base, values, 303)`, `
 values.Set("appointment[expires_at]","2024-03-01T03:40:30.1234567")
 webtest.AssertText(t,post(base,values,422),"Use at most six fractional digits.")
 path := post(base, values, 303)`)
			}
			edit("web/appointments_test.go", `path := post(base, values, 303)`, `
 values.Set("appointment[expires_at]","2024-02-29T23:40:30.`+fraction+`-04:00")
 path := post(base, values, 303)`)
			edit("web/appointments_test.go", `editPage := client.Get(path+"/edit", 200)`, `
 webtest.AssertText(t,client.Get(path,200),"2024-03-01T03:40:30.`+fraction+`Z")
 values.Set("appointment[expires_at]","2024-03-01T03:40:30.`+fraction+`")
 editPage:=client.Get(path+"/edit",200)`)
			edit("web/reviews_test.go", `"net/url"`, `adapter "`+adapter+`"
 "net/url"`)
			if backend == "sqlite" {
				for _, file := range []string{"web/reviews_test.go", "web/products_test.go"} {
					exposeSQLitePool(edit, file)
				}
			}
			checkReviewEdits(backend, edit)
			copySource("route_tree", "route_tree_test.go")
			copySource("preview", "preview_test.go")
			copySource("upload", "upload_test.go")
			copySource("review_import", "controllers/reviews/review_import.go")
			edit("web/views/reviews/new.html.grail", "FormWith(data) do", "FormWith(data, multipart: true) do")
			edit("web/views/reviews/new.html.grail", `{{ f.Submit("Save review") }}`, `<label>Review file <input type="file" name="draft"></label>
 <label>Import key <input type="password" name="import_key"></label>
 {{ f.Submit("Save review") }}`)
			edit("web/controllers/reviews/reviews_controller.go", "f.AddErrors(in.Validate())", `ok,err:=importDraft(c.Request,&in.Body)
 if err!=nil{return nil,err}
 errs:=in.Validate()
 if !ok {errs.Add(domain.Reviews.Body,"Check the review file and import key.")}
 f.AddErrors(errs)`)
			if backend == "postgres" {
				copySource("failures", "failures_test.go")
			}
			if browser {
				copySource("browser", "browser_test.go")
				edit("web/people_test.go", `const base =`, `if !t.Run("Browser", func(t *testing.T) { checkBrowser(t,handler,"scaffold.mjs") }) { return }
 const base =`)
			}
			// A middleware cookie can precede the form protection cookie.
			edit("web/people_test.go", "client := webtest.New", `app:=handler
 handler=http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
 http.SetCookie(w,&http.Cookie{Name:"theme",Value:"dark"})
 app.ServeHTTP(w,r)
 })
 client := webtest.New`)
			edit("web/people_test.go", `"net/url"`, `"net/url"
 "strings"
 "net/http"`)
			edit("web/people_test.go", `path := post(base, values, 303).Header().Get("Location")`, `
 for _,raw:=range [][]string{nil,{"1"},{"1","0"},{"0","0"},{"0","1","1"}} {
    rejected:=post(base,url.Values{"person[email]":{"a@example.org"},"person[bio]":{"Hi"},"person[active]":raw},422)
    if !strings.Contains(rejected.Body.String(),"person-active-error"){t.Fatal("missing checkbox error",rejected.Body)}
 }
 const key="person[delivery_on]"
 for _,raw:=range [][]string{{""},{"2023-02-29"},{"2024-02-29","2024-02-29"}}{
    values[key]=raw
    rejected:=post(base,values,422)
    if !strings.Contains(rejected.Body.String(),"person-delivery_on-error"){t.Fatal(rejected.Body)}
 }
 if !strings.Contains(client.Get(base,200).Body.String(),"No records here."){t.Fatal("invalid create persisted")}
 values.Set(key,"2024-02-29")
 const bio="\nTea & <coffee>\n"
 values.Set("person[bio]",bio)
 path := post(base, values, 303).Header().Get("Location")
 values.Set("_method","PATCH")
 for _,method:=range []string{"PATCH","DELETE"}{
 values.Set("_method",method)
 for _,raw:=range [][]string{nil,{""},{"-1"},{"0","0"},{"oops"},{"9223372036854775808"}}{
 values["version"]=raw
 post(path,values,400)
 }
 }
 values.Set("_method","PATCH")
 values.Set("version","0")
 values.Set(key,"2025-02-29")
 post(path,values,422)
 values.Set(key,"2024-02-29")
 editor:=client.Get(path+"/edit",200).Body.String()
 if !strings.Contains(editor,"2024-02-29"){t.Fatal("invalid edit persisted")}
 if !strings.Contains(editor,">\n\nTea &amp; &lt;coffee&gt;\n</textarea>"){t.Fatal("lost textarea",editor)}`)
			if backend == "sqlite" {
				// Force a replacement connection before exercising the generated handlers.
				edit("web/products_test.go", `handler, err := web.Routes(db)`, `
 if err := pool.PingContext(ctx); err != nil { t.Fatal(err) }
 pool.SetMaxIdleConns(0)
 pool.SetMaxIdleConns(1)
 var mode string
 var foreignKeys, busy int
 err := pool.QueryRowContext(ctx,"SELECT * FROM pragma_journal_mode, pragma_foreign_keys, pragma_busy_timeout").Scan(&mode, &foreignKeys, &busy)
 if err != nil || mode != "wal" || foreignKeys != 1 || busy != 5000 { t.Fatal(mode, foreignKeys, busy, err) }
 handler, err := web.Routes(db)`)
			}
			checkProductEdits(t, app, backend, edit)
			webName := "web"
			if backend == "sqlite" {
				webName = "httpweb"
				const path = "web/resources.go"
				src, err := shop.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				src = bytes.ReplaceAll(src, []byte("web."), []byte(webName+"."))
				src = bytes.Replace(src, []byte(`"github.com/mbriggs/grail/web"`), []byte(webName+` "github.com/mbriggs/grail/web"`), 1)
				if err := shop.WriteFile(path, src, 0600); err != nil {
					t.Fatal(err)
				}
			}
			startStock(t, app, backend, inApp, edit, copySource)
			command(bin, "db:prepare")
			checkWorker := shopCommand(t, "go", "run", "./cmd/worker", "check")
			checkWorker.Dir = app
			checkWorker.Env = append(slices.Clone(env), "GRAIL_SQLITE_PATH="+appEnv["GRAIL_SQLITE_PATH"], "RESET_KEY=")
			if out, err := checkWorker.CombinedOutput(); err != nil {
				t.Fatalf("worker before authentication: %v\n%s", err, out)
			}
			notice := command(bin, "g", "authentication")
			if backend == "sqlite" {
				// The edit link and PATCH must keep working after a wildcard rename.
				edit("web/controllers/password_resets_controller.go", `const resetParam = "token"`, `const resetParam = "credential"`)
			}
			command(bin, "fmt", "--check", "web/views/session", "web/views/passwords", "domain/password_mailer")
			if !bytes.Contains(notice, []byte("existing and new controllers embedding ApplicationController")) {
				t.Fatal("missing access change warning", string(notice))
			}
			for _, step := range []string{"bin/grail db:prepare", "go run ./cmd/create-user", "bin/grail server", "/session/new"} {
				if !bytes.Contains(notice, []byte(step)) {
					t.Fatalf("missing next step %q in %s", step, notice)
				}
			}
			evolveStock(t, app, backend, webName, edit, copySource)
			inApp("g", "scaffold", "Order", "number:string")
			inApp("g", "scaffold", "Question", "title:string", "lock_version:integer", "--under", "product")
			checkNestedAccess(edit)
			if after, err := shop.ReadFile("web/routes.go"); err != nil || !bytes.Equal(after, userRoutes) {
				t.Fatalf("modified application routes: %v", err)
			}
			copySource("order_states", "../domain/order_states_test.go")
			copySource("preferences", "../domain/preferences.go")
			copySource("preferences_test", "../domain/preferences_test.go")
			checkOrderFields(t, app, backend, edit)
			command(bin, "g", "migration", "AddPhotoKeyToUsers", "photo_key:string")
			copySource("email", "email_test.go")
			checkEmailIdentity(backend, edit)
			copySource("passwords", "passwords_test.go")
			// Pages under a kilobyte are never compressed, so make them longer.
			padding := `<meta name="padding" content="` + strings.Repeat("mug ", 300) + `">`
			edit("web/views/layouts/application.html.grail", `<meta charset="utf-8">`, `<meta charset="utf-8">`+padding)
			copySource("reset_lock", "../domain/reset_lock_test.go")
			checkResetWait(backend, edit)
			if browser {
				edit("web/passwords_test.go", "// browser reset", `t.Run("Browser",func(t *testing.T){
 mux:=http.NewServeMux()
 routes,err:=web.Routes(db)
 if err!=nil{t.Fatal(err)}
 mux.Handle("/",routes)
 mux.HandleFunc("GET /test-inbox",func(w http.ResponseWriter,r *http.Request){
 path,err:=receive(r.Context())
 if err!=nil{t.Error("missing mail",err);w.WriteHeader(500);return}
 w.Write([]byte(path))
 })
 checkBrowser(t,mux,"passwords.mjs")
 })`)
				edit("web/sessions_test.go", "handler, err := web.Routes(db)", `t.Run("Browser",func(t *testing.T){
 routes,err:=web.Routes(db)
 if err!=nil{t.Fatal(err)}
 checkBrowser(t,routes,"session.mjs")})
 handler, err := web.Routes(db)`)
			}
			// Give only the sign-in action a guest layout. Rejections render
			// that page from Create, while Show keeps the application layout.
			if err := shop.WriteFile("web/views/layouts/guest.html.grail", []byte("<!doctype html>"+padding+`<main id="guest">{{ data }}</main>`), 0600); err != nil {
				t.Fatal(err)
			}
			edit("web/sessions_test.go", `if !strings.Contains(guest.Get("/session/new?return_to`, `if strings.Count(guest.Get("/session/new",200).Body.String(), `+"`<div class=\"row\">`"+`)!=2 {t.Fatal("unstyled sign-in rows")}
 if !strings.Contains(guest.Get("/session/new?return_to`)
			edit("web/controllers/sessions_controller.go", `web.Page("session/new", (*SessionsController).New)`, `web.Page("session/new", (*SessionsController).New).WithLayout("layouts/guest")`)
			edit("web/controllers/sessions_controller.go", "Check your email address and password.", "Check your shop credentials.")
			edit("domain/password_mailer/reset.text.grail", "If you did not request", "Shop support: If you did not request")
			if err := appCLI.run(t.Context(), []string{"g", "authentication"}); err == nil {
				t.Fatal("regenerated authentication")
			}
			inApp("db:migrate")
			inApp("db:generate", "--check")
			if got, err := shop.ReadFile(controller); err != nil || !bytes.Equal(got, edited) {
				t.Fatalf("scaffolding or record regeneration changed the edited controller: %v", err)
			}
			installExample(t, "../../params/README.md", "Partial edits", filepath.Join(app, "input", "listing.go"))
			installExample(t, "../../model/README.md", "Shared responses", filepath.Join(app, "input", "errors.go"))
			copySource("input", "../input/input_test.go")
			edit("input/input_test.go", "// listing upload fields", guideBlock(t, "../../params/README.md", "File fields", "go"))
			const guide = "../../examples/guides/web/content/portrait.md"
			installExample(t, guide, "Store the original and preview {#store}", filepath.Join(app, "photos", "store.go"))
			copySource("portrait", "portrait_test.go")
			limits := guideBlock(t, guide, "Limit portrait uploads {#limit-portrait-uploads}", "go")
			edit("web/resources.go", "import (", `import (
	"example.com/shop/photos"
	"example.com/shop/web/controllers/users"`)
			edit("web/resources.go", webName+".FormProtection{SessionCookie: controllers.SessionCookie}", strings.ReplaceAll(limits, "web.", webName+"."))
			installExample(t, guide, "Check the account {#controller}", filepath.Join(app, "web", "controllers", "users", "portrait_controller.go"))
			route := guideBlock(t, guide, "Register the actions and form {#routes}", "go")
			edit("web/resources.go", "// grail:resources", strings.ReplaceAll(route, "web.", webName+".")+"\n// grail:resources")
			const signout = `{{ ButtonTo("Sign out", "/session", method: "delete") }}`
			edit("web/views/session/show.html.grail", signout, signout+"\n"+guideBlock(t, guide, "Limit portrait uploads {#limit-portrait-uploads}", "grail"))
			testcases.CheckControllers(t, filepath.Join(app, "web"))
			command("go", "mod", "tidy")
			if data, err := shop.ReadFile("web/controllers/sessions_controller.go"); err != nil || !bytes.Contains(data, []byte("Check your shop credentials.")) {
				t.Fatal("lost edited session action", err)
			}
			if data, err := shop.ReadFile("domain/password_mailer/reset.text.grail"); err != nil || !bytes.Contains(data, []byte("Shop support:")) {
				t.Fatal("lost edited reset mail", err)
			}
			edit("web/access_test.go", "const want = 200", "const want = 302")
			checkGuest()
			openCatalog(edit, webName)
			// These three wrap the handler by hand, which hides its routes. The other resources check theirs.
			for _, name := range []string{"people", "products", "reviews"} {
				uncheckRoutes(t, app, "web/"+name+"_test.go")
			}
			command(bin, "lint", ".")

			// Force a failed lookup with a non-empty session. A database
			// failure must never look like a guest login redirect.
			stop := "pool.Close()"
			if backend == "postgres" {
				edit("web/sessions_test.go", `"net/http"`, `"net/http"
 "github.com/mbriggs/grail/record/pg"`)
				stop = "tx.Rollback(ctx)"
				edit("web/sessions_test.go", "handler, err := web.Routes(db)", `tx,err:=pg.Unwrap(db.(record.Tx))
 if err!=nil { t.Fatal(err) }
 handler, err := web.Routes(db)`)
			} else {
				exposeSQLitePool(edit, "web/sessions_test.go")
			}
			edit("web/sessions_test.go", `client.Post("/session", values, 429)`, `client.Post("/session", values, 429)
 if err:=`+stop+`;err!=nil{t.Fatal(err)}
 if w:=client.Get("/orders?token=private-request-secret",500);w.Header().Get("Location")!=""{t.Fatal(w.Header())}`)
			out := testShop()
			if !bytes.Contains(out, []byte("source=application.action_dispatch")) || bytes.Contains(out, []byte("private-request-secret")) {
				t.Fatal("missing or unredacted request failure report")
			}
			// Use the application database after all concurrent reset tests exit.
			seed := `INSERT INTO grail_jobs.pending(queue,payload,environment) VALUES('passwords.reset','"private-job-secret"','{"request_id":"boot-42"}')`
			if backend == "sqlite" {
				seed = `INSERT INTO grail_jobs_pending(queue,payload,environment) VALUES('passwords.reset',CAST('"private-job-secret"' AS BLOB),CAST('{"request_id":"boot-42"}' AS BLOB))`
			}
			if err := shop.WriteFile("db/seeds.sql", []byte(seed+";"), 0600); err != nil {
				t.Fatal(err)
			}
			inApp("db:seed")
			executables := t.TempDir()
			command("go", "build", "-o", executables, ".", "./cmd/worker", frameworkModule+"/cmd/grail")
			checkShopBoot(t, backend, app, executables, env)
			if !bytes.Contains(out, []byte("--- PASS: TestPreview (")) {
				t.Fatalf("standalone preview did not run:\n%s", out)
			}
			if !bytes.Contains(out, []byte("--- PASS: TestReviews (")) || !bytes.Contains(out, []byte("--- PASS: TestOrders (")) || !bytes.Contains(out, []byte("--- PASS: TestCatalogAccess (")) || !bytes.Contains(out, []byte("--- PASS: TestRouteTree (")) {
				t.Fatalf("edited routes did not run:\n%s", out)
			}
			if !bytes.Contains(out, []byte("--- PASS: TestOrderPreferences (")) || !bytes.Contains(out, []byte("order preferences "+preferenceTrace+"\n")) {
				t.Fatalf("unexpected order preferences in generated shop:\n%s", out)
			}
			if !bytes.Contains(out, []byte("--- PASS: TestOrderStates (")) || !bytes.Contains(out, []byte("order states "+orderStateTrace+"\n")) {
				t.Fatalf("unexpected order states in generated shop:\n%s", out)
			}
			if !bytes.Contains(out, []byte("--- PASS: TestEmailIdentity (")) || !bytes.Contains(out, []byte("email identity "+emailIdentityTrace+"\n")) {
				t.Fatalf("unexpected email normalization in generated shop:\n%s", out)
			}
			if !bytes.Contains(out, []byte("reset policy "+resetPolicyTrace+"\n")) {
				t.Fatalf("unexpected reset policy in generated shop:\n%s", out)
			}
			for _, name := range []string{"TestItems", "TestStockEditor", "TestSharedWorker", "TestCharges", "TestOffers", "TestAppointments", "TestListingEdit", "TestValidationResponses", "TestPasswordReset/Portrait"} {
				if !bytes.Contains(out, []byte("--- PASS: "+name+" (")) {
					t.Fatal("missing shop check", name, string(out))
				}
			}
			if !bytes.Contains(out, []byte("--- PASS: TestResetWait (")) || !bytes.Contains(out, []byte("--- PASS: TestPasswordReset (")) || !bytes.Contains(out, []byte("--- PASS: TestSessions (")) {
				t.Fatalf("session flow did not run:\n%s", out)
			}
			if backend == "postgres" && !bytes.Contains(out, []byte("--- PASS: TestShopRejection (")) {
				t.Fatalf("generated failure checks did not run:\n%s", out)
			}
			if browser {
				for _, name := range []string{"TestPasswordReset", "TestPeople", "TestSessions"} {
					if !bytes.Contains(out, []byte("--- PASS: "+name+"/Browser (")) {
						t.Fatalf("generated %s browser flow did not run:\n%s", name, out)
					}
				}
			}
		})
	}
}

// Submit a create and a reassignment through the generated controller.
// Try deleting the selected product on another connection precisely
// between the last existence check and the write.
func checkReviewLocks(backend string, edit func(string, string, string)) {
	open := `other,err:=pgx.Connect(ctx,os.Getenv("GRAIL_APP_TEST_URL"))
 if err!=nil{t.Fatal(err)}
 defer other.Close(ctx)`
	remove := `_,err:=other.Exec(ctx,"DELETE FROM products WHERE id IN (SELECT id FROM products WHERE id=$1 FOR UPDATE NOWAIT)",parent.ID)
 native,ok:=errors.AsType[interface{error; SQLState() string}](err)
 if !ok || native.SQLState()!="55P03"{t.Errorf("expected product lock, got %v",err)}`
	if backend == "sqlite" {
		edit("web/reviews_test.go", `"net/url"`, `"net/url"; "github.com/mbriggs/grail/testdb"`)
		open = `file:=testdb.SQLitePath(t,pool)
 uri:=url.URL{Scheme:"file",Path:file,RawQuery:"mode=rw&_txlock=immediate&_pragma=foreign_keys(1)"}
 other,err:=sql.Open("sqlite",uri.String())
 if err!=nil{t.Fatal(err)}
 defer other.Close()
 other.SetMaxOpenConns(1)
 if _,err:=other.ExecContext(ctx,"PRAGMA busy_timeout=0");err!=nil{t.Fatal(err)}`
		remove = `_,err:=other.ExecContext(ctx,"DELETE FROM products WHERE id=?",parent.ID)
 native,ok:=errors.AsType[interface{error; Code() int}](err)
 if !ok || native.Code()!=5{t.Errorf("expected SQLite writer lock, got %v",err)}`
	} else {
		edit("web/reviews_test.go", `"net/url"`, `"net/url"; "os"; "github.com/jackc/pgx/v5"`)
	}
	edit("domain/review/input.go", "type Input struct", "type BeforeReviewWrite struct{}\ntype Input struct")
	edit("domain/review/input.go", "if id == 0 {", `if before,ok:=ctx.Value(BeforeReviewWrite{}).(func());ok{before()}
 if id == 0 {`)
	edit("web/reviews_test.go", "// competing deletion", open+`
 var review string
 for _,name:=range []string{"Race create","Race update"}{
    parent,err:=(productinput.Input{Name:name}).Save(ctx,adapter.Wrap(other),0)
    if err!=nil{t.Fatal(err)}
    submissions:=0
    before:=func(){
        submissions++
        `+remove+`
    }
    form:=url.Values{"review[product_id]":{strconv.FormatInt(parent.ID,10)},"review[body]":{name}}
    target:=base
    if review!=""{target=review;form.Set("_method","PATCH")}
    original:=ctx
    ctx=context.WithValue(ctx,reviewinput.BeforeReviewWrite{},before)
    w:=post(target,form,303)
    ctx=original
    if submissions!=1{t.Fatal("missed write",submissions)}
    review=w.Header().Get("Location")
    if !strings.Contains(client.Get(review,200).Body.String(),"<dd>"+name+"</dd>"){t.Fatal("lost review")}
 }
 post(review,url.Values{"_method":{"DELETE"}},303)`)
}

// The application knows the required parent fields. Use its public request
// path and the assigned IDs, including when the sequence has advanced.
func checkReviewEdits(backend string, edit func(string, string, string)) {
	constraint := `native,ok:=errors.AsType[interface{error; SQLState() string}](failure)
 if !ok || native.SQLState()!="23503"{t.Fatal("missing PostgreSQL foreign key",failure)}`
	if backend == "sqlite" {
		constraint = `native,ok:=errors.AsType[interface{error; Code() int}](failure)
 if !ok || native.Code()!=787{t.Fatal("missing SQLITE_CONSTRAINT_FOREIGNKEY",failure)}`
	}
	edit("web/reviews_test.go", "client := webtest.New", `ctx:=t.Context()
 app:=handler
 handler=http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){app.ServeHTTP(w,r.WithContext(ctx))})
 client := webtest.New`)
	edit("web/reviews_test.go", `"example.com/shop/web"`, `"example.com/shop/web"
 "github.com/mbriggs/grail/model"
 "net/http"
 productinput "example.com/shop/domain/product"
 reviewinput "example.com/shop/domain/review"
 "context"`)
	// Run last. The rejected foreign key aborts a PostgreSQL transaction.
	edit("web/reviews_test.go", "client.Get(path, 404)\n\tclient.Get(base+\"/\"+strconv.FormatInt(exampleReview(t, db, client), 10), 200)\n}", `client.Get(path,404)
 values.Del("_method")
 product := func(name string) string {
     path:=post("/products",url.Values{"product[name]":{name},"product[inventory_count]":{"1"}},303).Header().Get("Location")
     return strings.TrimPrefix(path,"/products/")
 }
 first,second:=product("Tea"),product("Coffee")
 fields:=map[string]string{"review[product_id]":first,"review[body]":"","import_key":"wrong-import-key"}
 postFiles(t,client,token,base,fields,[]string{"draft"},422)
 fields["import_key"]="demo-import-key"
 for _,files:=range [][]string{{"draft","draft"},{"draft","import_key"},{"draft","review[body]"}}{
    postFiles(t,client,token,base,fields,files,422)
 }
 fields["draft"]=""
 postFiles(t,client,token,base,fields,[]string{"draft"},422)
 delete(fields,"draft")
 if found,err:=domain.Reviews.Exists(ctx,db);err!=nil || found {t.Fatal("rejected upload persisted",found,err)}
 imported:=postFiles(t,client,token,base,fields,[]string{"draft"},303).Header().Get("Location")
 if !strings.Contains(client.Get(imported,200).Body.String(),"A private &lt;draft&gt;"){t.Fatal("missing imported review")}
 post(imported,url.Values{"_method":{"DELETE"}},303)
 values.Set("review[product_id]",first)
 path=post(base,values,303).Header().Get("Location")
 check:=func(want string){
     t.Helper()
     if !strings.Contains(client.Get(path,200).Body.String(),"<dd>"+want+"</dd>"){t.Fatal("wrong parent",want)}
 }
 check("Tea")
 values.Set("_method","PATCH")
 for _,raw:=range [][]string{{first,second},{"9223372036854775807"},{"9223372036854775808"}}{
    values["review[product_id]"]=raw
    w:=post(path,values,422)
    if !strings.Contains(w.Body.String(),"review-product_id-error"){t.Fatal(w.Body)}
    check("Tea")
 }
 values.Set("review[product_id]",second)
 post(path,values,303)
 check("Coffee")
 post(path,url.Values{"_method":{"DELETE"}},303)
 client.Get(path,404)
 // competing deletion
 const missing = 9223372036854775807
 _,invalid:=(reviewinput.Input{ProductID:missing,Body:"Missing"}).Save(ctx,db,0)
 issues,validErr:=errors.AsType[model.Errors[domain.Review]](invalid)
 if !validErr || !issues.Has(domain.Reviews.ProductID){t.Fatal("missing product was not a validation failure",invalid)}
 // Bypass input validation. The database still enforces the relationship.
 _,failure:=domain.Reviews.Create(ctx,db,domain.Reviews.ProductID.Set(missing),domain.Reviews.Body.Set("Missing"))
 `+constraint+"\n}")
	checkReviewLocks(backend, edit)
}

// Add a column after scaffolding. Reject redundant writes even if the
// assigned values are identical and the timestamps have coarse precision.
func checkProductEdits(t *testing.T, app, backend string, edit func(string, string, string)) {
	t.Helper()
	const column = "ALTER TABLE products ADD COLUMN private_note TEXT NOT NULL DEFAULT 'internal';\n"
	trigger := `CREATE FUNCTION guard_product() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'unexpected update'; END $$;
CREATE TRIGGER guard_product BEFORE UPDATE ON products FOR EACH ROW
WHEN (OLD.name = NEW.name OR NEW.private_note <> OLD.private_note)
EXECUTE FUNCTION guard_product();`
	if backend == "sqlite" {
		trigger = `CREATE TRIGGER guard_product BEFORE UPDATE ON products
WHEN OLD.name = NEW.name OR NEW.private_note <> OLD.private_note
BEGIN SELECT RAISE(ABORT, 'unexpected update'); END;`
	}
	if _, err := migrate.Create(filepath.Join(app, "db/migrate"), "guard_product", column+trigger, ""); err != nil {
		t.Fatal(err)
	}
	const file = "web/products_test.go"
	if backend == "sqlite" {
		edit(file, "client := webtest.New", `
 cancel:=errors.New("discard import")
 err=db.Transaction(ctx,func(tx record.Tx)error{
   in:=productinput.Input{Name:"Sample"}
   product,err:=in.Save(ctx,tx,0)
   if err!=nil{return err}
   in.Name="Updated sample"
   if _,err=in.Save(ctx,tx,product.ID);err!=nil{return err}
   return cancel
 })
 if !errors.Is(err,cancel){t.Fatal("nested product save",err)}
 if found,err:=domain.Products.Where(domain.Products.Name.Eq("Updated sample")).Exists(ctx,db);err!=nil || found{t.Fatal("rollback",found,err)}
 client := webtest.New`)
	}
	edit(file, `"example.com/shop/web"`, `"example.com/shop/web"
 "example.com/shop/web/controllers"
 productinput "example.com/shop/domain/product"`)
	edit(file, `"net/url"`, `"net/url"
 "net/http"`)
	edit(file, "client := webtest.New", `
 var accept string
 app:=handler
 handler=http.HandlerFunc(func(w http.ResponseWriter,req *http.Request){
 if accept!=""{req.Header.Set("Accept",accept)}
 app.ServeHTTP(w,req)
 if w.Header().Get("Vary")!="Accept"{t.Fatalf("missing Vary on %s %s: %v",req.Method,req.URL.Path,w.Header())}
 })
 client := webtest.New`)
	edit(file, `values.Set("product[name]", "42")`, `
 if _, err := (productinput.Input{Name:"Cup", InventoryCount:-1}).Save(ctx,db,0); err == nil || !strings.Contains(err.Error(),"Cannot have negative stock.") {
    t.Fatal("direct validation",err)
 }
 values.Set("product[private_note]", "submitted")
 post(path,values,303)
 values.Set("product[name]", "42")`)
	edit(file, `post(path, url.Values{"_method": {"DELETE"}}, 303)`, `
 product, err := domain.Products.Where(domain.Products.Name.Eq("42")).First(ctx,db)
 if err != nil || product.PrivateNote != "internal" { t.Fatal(product,err) }
 postFiles(t,client,token,base,map[string]string{"product[name]":"Unwanted","product[inventory_count]":"1"},[]string{"product[name]"},422)
 accept="application/json"
 client.Get(base,406)
 client.Get(path,406)
 client.Get(path+"/edit",406)
 client.Get(base+"/new",406)
 post(base,url.Values{"product[name]":{"Unwanted"},"product[inventory_count]":{"1"}},406)
 if found,err:=domain.Products.Where(domain.Products.Name.Eq("Unwanted")).Exists(ctx,db);err!=nil||found{t.Fatal(found,err)}
 accept="text/html;q=0, */*"
 post(path,url.Values{"_method":{"PATCH"},"product[name]":{"Changed"},"product[inventory_count]":{"1"}},406)
 post(path,url.Values{"_method":{"DELETE"}},406)
 accept="application/json, text/*;q=0.5"
 if !strings.Contains(client.Get(path,200).Body.String(),"<dd>42</dd>"){t.Fatal("rejected write changed product")}
 post(path,url.Values{"_method":{"DELETE"}},303)`)
}

func TestNewAppRejectsInvalidTargets(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, args := range [][]string{{dir}, {"--module", "github.com/mbriggs/grail", filepath.Join(dir, "shop")}, {"--module", "bad module", filepath.Join(dir, "bad")}} {
		if err := newApp(t.Context(), args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func customizeProductFields(edit func(string, string, string)) {
	edit("web/views/products/new.html.grail", `{{ f.Rows() }}`, `{{ f.Errors() }}
  <fieldset>
    <legend>Initial stock</legend>
    {{ f.Row("inventory_count") }}
  </fieldset>
  {{ f.Row("name") }}`)
	// One renderer restyles every generated form, including the sign-in page's.
	const application = "web/controllers/application_controller.go"
	edit(application, "RequestHelpers: c.RequestHelpers()", "RequestHelpers: c.RequestHelpers().WithRenderer(controls)")
	edit(application, "import (", `import (
 "html/template"`)
	edit(application, "type ApplicationController struct {", `func controls(c web.Control) (template.HTML, error) {
 if c.IsInput() {c.Class = "input"}
 if c.Kind == "row" {c.Class = "row"}
 return c.HTML()
}

type ApplicationController struct {`)
	edit("web/products_test.go", "token := webtest.Token(t, page)", `bodyNew:=page.Body.String()
 if strings.Count(bodyNew,"class=\"input\"")!=2{t.Fatal("unstyled controls",bodyNew)}
 count:=strings.Index(bodyNew, "product[inventory_count]")
 if count<0 || count>=strings.Index(bodyNew,"product[name]"){t.Fatal("custom field order",bodyNew)}
 token := webtest.Token(t, page)`)
}

// Show needs more than a record. Edit and rejected writes still need only
// the original lookup. Keep the earlier customization through later generators.
func enrichProductShow(edit func(string, string, string)) {
	const controller = "web/controllers/products/products_controller.go"
	edit(controller, "func (c *ProductsController) Show(ctx context.Context, id int64) (domain.Product, error) {\n\treturn c.find(ctx, id)", `type productDetail struct {
 domain.Product
 LowStock bool
}

func (c *ProductsController) Show(ctx context.Context, id int64) (productDetail, error) {
 p, err := c.find(ctx,id)
 return productDetail{Product:p, LowStock:p.InventoryCount < 100}, err`)
	edit("web/views/products/show.html.grail", "<dl>", `{% if data.LowStock %}<strong>Low stock</strong>{% end %}<dl>`)
}

// Add the same helper and standalone rendering path as the original shop
// comparison before generating a second resource. Both edits must survive.
func addStockCard(t *testing.T, app string, edit func(string, string, string)) {
	t.Helper()
	edit("web/controllers/application_controller.go", `"io/fs"`, `"io/fs"
 "fmt"
 "example.com/shop/domain"`)
	edit("web/controllers/application_controller.go", "type ApplicationHelper struct{ helper.Base }", `type ApplicationHelper struct{ helper.Base }

func (ApplicationHelper) Stock(p domain.Product) string {
 return fmt.Sprintf("%s · %d left",p.Name,p.InventoryCount)
}

const card web.View[ApplicationHelper,domain.Product]="products/_card.html.grail"
func (c ApplicationController) StockCard(p domain.Product)(string,error){
 c.LoadViews(card)
 html,err:=card.Render(c.Views.Snapshot(),ApplicationHelper{},p)
 return string(html),err
}`)
	if err := os.WriteFile(filepath.Join(app, "web/views/products/_card.html.grail"), []byte(`<strong>{{ Stock(data) }}</strong>`), 0600); err != nil {
		t.Fatal(err)
	}
	edit("web/views/products/show.html.grail", "<dl>", `{% render "card", data.Product %}<dl>`)
	edit("web/products_test.go", `webtest.AssertText(t, client.Get(path, 200), "Product saved.")`, `body := client.Get(path, 200).Body.String()
 row,err:=domain.Products.Where(domain.Products.Name.Eq("A & <B>")).First(ctx,db)
 if err!=nil{t.Fatal(err)}
 renderer:=controllers.ApplicationController{Files:os.DirFS(".")}
 html,err:=renderer.StockCard(*row)
 if err!=nil||!strings.Contains(body,"<strong>Low stock</strong>")||!strings.HasPrefix(html,"<strong>A &amp; &lt;B&gt; · ")||!strings.HasSuffix(html," left</strong>")||strings.Count(body,html)!=1{t.Fatal(html,err,body)}`)
	edit("web/products_test.go", `path := post(base, values, 303)`, `values.Set("product[name]","A & <B>")
 path := post(base, values, 303)`)
}

func checkOrderFields(t *testing.T, app, backend string, edit func(string, string, string)) {
	t.Helper()
	integer, settings := "BIGINT", "JSONB"
	if backend == "sqlite" {
		integer, settings = "INTEGER", "TEXT"
		edit("domain/preferences.go", "new(jsontext.Value(after))", "new(string(after))")
	}
	sql := "ALTER TABLE orders ADD COLUMN stage " + integer + " DEFAULT 10;\nALTER TABLE orders ADD COLUMN carrier TEXT DEFAULT 'P';"
	sql += "\nCREATE TABLE order_preferences (order_id " + integer + " PRIMARY KEY REFERENCES orders(id), note TEXT NOT NULL DEFAULT '', settings " + settings + ", lock_version " + integer + " NOT NULL DEFAULT 0);"
	if _, err := migrate.Create(filepath.Join(app, "db/migrate"), "add_order_fields", sql, ""); err != nil {
		t.Fatal(err)
	}
}

func checkEmailIdentity(backend string, edit func(string, string, string)) {
	if backend == "sqlite" {
		edit("web/email_test.go", "// query pending jobs", `query,pending:=pool.QueryRowContext,"grail_jobs_pending"`)
		edit("web/email_test.go", "// acquire writers", `pool.SetMaxOpenConns(2)
a,err:=pool.Conn(ctx)
 if err!=nil{t.Fatal(err)}
 defer a.Close()
 b,err:=pool.Conn(ctx)
 if err!=nil{t.Fatal(err)}
 defer b.Close()`)
	} else {
		edit("web/email_test.go", "// query pending jobs", `query,pending:=pool.QueryRow,"grail_jobs.pending"`)
		edit("web/email_test.go", "// acquire writers", `a,err:=pool.Acquire(ctx)
 if err!=nil{t.Fatal(err)}
 defer a.Release()
 b,err:=pool.Acquire(ctx)
 if err!=nil{t.Fatal(err)}
 defer b.Release()`)
	}
}

// PostgreSQL blocks the second write. An immediate SQLite transaction
// must acquire the writer before its first statement.
func checkResetWait(backend string, edit func(string, string, string)) {
	hold := `
 writer,err:=pool.Acquire(ctx)
 if err!=nil{t.Fatal(err)}
 defer writer.Release()
 tx,err:=pool.Begin(ctx)
 if err!=nil{t.Fatal(err)}
 release:=func()error{return tx.Rollback(ctx)}
 defer release()
 if _,err:=tx.Exec(ctx,"SELECT id FROM sessions WHERE user_id=$1 FOR UPDATE",user.ID);err!=nil{t.Fatal(err)}
 waiting:=func()bool{
 var blocked bool
 err:=tx.QueryRow(ctx,"SELECT pg_backend_pid() = ANY(pg_blocking_pids($1))",int32(writer.Conn().PgConn().PID())).Scan(&blocked)
 if err!=nil{t.Fatal(err)}
 return blocked
 }`
	if backend == "sqlite" {
		hold = `
 pool.SetMaxOpenConns(2)
 writer:=pool
 tx,err:=pool.BeginTx(ctx,nil)
 if err!=nil{t.Fatal(err)}
 release:=tx.Rollback
 defer release()
 waiting:=func()bool{return pool.Stats().InUse==2}`
		edit("web/passwords_test.go", "// release retry", `var retryID int64
 if err:=pool.QueryRowContext(ctx,"UPDATE grail_jobs_pending SET available_at=1 WHERE queue='passwords.reset' AND attempts=1 RETURNING id").Scan(&retryID);err!=nil{t.Fatal(err)}`)
	} else {
		edit("web/passwords_test.go", "// release retry", `var retryID int64
 if err:=pool.QueryRow(ctx,"UPDATE grail_jobs.pending SET available_at=now() WHERE queue='passwords.reset' AND attempts=1 RETURNING id").Scan(&retryID);err!=nil{t.Fatal(err)}`)
	}
	edit("domain/reset_lock_test.go", "// hold writer", hold)
}

// Allow only catalog reads after checking the inherited default. A new
// collection action still needs a session, including through an alias.
func openCatalog(edit func(string, string, string), webName string) {
	edit("web/controllers/products/products_controller.go", "type ProductsController struct", `func (*ProductsController) Filters() web.Filters[*ProductsController] {
 return web.Filters[*ProductsController]{{Skip:"sign_in",Only:[]string{"Index","Show","Viewer"}}}
}
func (c *ProductsController) Viewer(context.Context)(web.Response,error){
 if c.UserID==0{return web.Head(202),nil}
 return web.Head(204),nil
}
func (c *ProductsController) Export(context.Context)(web.Response,error){
 return func(w http.ResponseWriter)error{
    if c.UserID==0 {w.WriteHeader(500)} else {w.WriteHeader(204)}
    return nil
 },nil
}
type ProductsController struct`)
	edit("web/controllers/products/products_controller.go", "web.Methods[*ProductsController]{", `web.Methods[*ProductsController]{
 Custom:web.Custom[*ProductsController]{"Export":(*ProductsController).Export,"Viewer":(*ProductsController).Viewer},`)
	edit("web/resources.go", `products := `+webName+`.NewRoutes(mux).Resources(pathProducts, "id", products.Actions(app, pathProducts))`, `
 catalog:=products.Actions(app, pathProducts)
 products:=`+webName+`.NewRoutes(mux).Resources(pathProducts,"id",catalog)
 products.Collection("GET","export",catalog.Custom("Export"))
 products.Collection("GET","viewer",catalog.Custom("Viewer"))
 mux.HandleFunc("GET /export",catalog.Custom("Export"))`)
	edit("web/products_test.go", "const base =", `
 guest:=webtest.New(t,handler,"http://shop.example").Get
 guest("/products",200)
 guest("/products/viewer",202)
 client.Get("/products/viewer",204)
 guest("/products/export",302)
 guest("/export",302)
 guest("/orders",302)
 guest("/products/invalid/edit",302)
 const base =`)
	edit("web/products_test.go", "client.AssertRoutes(client.Get(base, 200))", `guest(path,200)
 client.Get("/products/export",204)
 client.Get("/export",204)
 client.AssertRoutes(client.Get(base, 200))`)
}

func uncheckRoutes(t *testing.T, app, file string) {
	t.Helper()
	root := sourceRoot(t, app)
	src, err := root.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	checked := regexp.MustCompile(`(?m)client\.AssertRoutes\((\w+|client\.Get\(.*\))\)$`)
	plain := checked.ReplaceAll(src, []byte("_ = $1"))
	if bytes.Equal(plain, src) {
		t.Fatal(file, "checks no routes")
	}
	if err := root.WriteFile(file, plain, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Keep the underlying SQLite pool available to tests that exercise connection state.
func exposeSQLitePool(edit func(string, string, string), path string) {
	edit(path, "import (", `import (
 "example.com/shop/internal/boot"
 "example.com/shop/internal/testapp"`)
	edit(path, "db := requestDB(t)", `pool:=testapp.Database(t)
 db:=boot.Wrap(pool)`)
}
