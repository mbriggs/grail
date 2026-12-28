package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const audienceControllers = `package audience

import (
	"example.org/shop/desk"
	"example.org/shop/web/controllers"
	"github.com/mbriggs/grail/web"
)

type AudienceController struct{ controllers.ApplicationController }

// OutreachController needs a service that a generator can't make.
type OutreachController struct {
	AudienceController
	desk desk.Desk
}

func (c *OutreachController) Shown() string { return c.desk.Name }

func Register(root web.Routes, app controllers.ApplicationController, d desk.Desk) {
	b := AudienceController{app}
	registerPeople(root, b)
	o := OutreachController{AudienceController: b, desk: d}
	_ = o
}

func registerPeople(web.Routes, AudienceController) {}
`

// The generated tests run in a real application, first without sign-in and then with it.
func TestPackageController(t *testing.T) {
	t.Parallel()
	shop := newGeneratedShop(t)
	command, read, write := shop.command, shop.read, shop.write
	grail := shop.generate
	test := func() { t.Helper(); shop.run("go", "test", "./...") }
	edit := func(path, before, after string) {
		t.Helper()
		src := read(path)
		if strings.Count(src, before) != 1 {
			t.Fatalf("%s doesn't have one %q", path, before)
		}
		write(path, strings.Replace(src, before, after, 1))
	}

	grail("g", "controller", "billing/invoices", "index", "show", "--member", "approve:post")
	mentions(t, grail("g", "controller", "billing/exports", "--collection", "nightly:post"), "no page here can send these", "POST   /billing/exports/nightly")
	mentions(t, grail("g", "controller", "billing/totals", "index", "destroy"), "leaves out DELETE /billing/totals/1")
	grail("g", "controller", "billing/refunds", "new", "create", "edit", "update", "destroy", "--collection", "preview:post", "--collection=reach:get", "--member", "re-send:put")
	grail("g", "controller", "billing/overview", "--root", "show", "create", "update", "destroy", "--member", "refresh:post", "--member", "status:get")
	mentions(t, read("web/billing_overview_test.go"), `client.Get("/billing", 200)`, `client.Get("/billing/status", 200)`, `client.Press("/billing", "Create overview", nil, 501)`, `client.Press("/billing", "Save overview", nil, 501)`, `client.Press("/billing", "Refresh overview", nil, 501)`)
	const billing = "web/controllers/billing/billing_controller.go"
	mentions(t, read(billing), "\tregisterInvoices(root, base)\n\tregisterExports(root, base)\n\tregisterTotals(root, base)\n\tregisterRefunds(root, base)\n\tregisterOverview(root, base)\n\t// grail:controllers\n")
	mentions(t, read("web/billing_refunds_test.go"), `client.Press("/billing/refunds/new", "Preview refund", nil, 501)`, `client.Get("/billing/refunds/0/edit", 404)`)
	test()

	grail("g", "authentication")
	grail("db:prepare")
	write("desk/desk.go", "package desk\n\ntype Desk struct{ Name string }\n")
	const audience = "web/controllers/audience/audience_controller.go"
	write(audience, audienceControllers)
	out := grail("g", "controller", "audience/letters", "new", "create", "edit", "update", "--base", "Outreach", "--collection", "preview:post", "--collection", "reach:get")
	mentions(t, out, "Add this to Register in "+audience+":\n\n\tregisterLetters(root, o)\n", "No test was written", "PATCH  /audience/letters/1\n", "GET    /audience/letters/reach")
	if read(audience) != audienceControllers {
		t.Error("edited a file without a marker")
	}
	edit(audience, "\t_ = o\n", "\tregisterLetters(root, o)\n\t// grail:controllers\n")
	edit("web/resources.go", "\t// grail:resources", "\taudience.Register(web.NewRoutes(mux), app, desk.Desk{Name: \"Shop\"})\n\t// grail:resources")
	edit("web/resources.go", "import (", "import (\n\t\"example.org/shop/desk\"\n\t\"example.org/shop/web/controllers/audience\"")
	grail("g", "controller", "audience/photos", "show", "--base", "OutreachController", "--member", "withdrawal:post")
	grail("g", "controller", "audience/reports", "index", "--base", "Application")
	mentions(t, read(audience), "registerPhotos(root, o)", "registerReports(root, app)")
	test()

	for want, args := range map[string][]string{
		"no NopeController that embeds ApplicationController. Choose one with --base: AudienceController, OutreachController, ApplicationController": {"audience/x", "index", "--base", "Nope"},
		"already declares LettersController":    {"audience/letters", "index", "--base", "Outreach"},
		"can't generate Shown":                  {"audience/x", "--member", "shown:post", "--base", "Outreach"},
		"--member publish:post":                 {"audience/x", "publish"},
		"need a package":                        {"x", "index", "--base", "Outreach"},
		"such as approve:post":                  {"audience/x", "--member", "approve"},
		"Index is listed twice":                 {"audience/x", "index", "--member", "index:get"},
		`both have the button "Save x"`:         {"audience/x", "new", "create", "--collection", "save:post", "--base", "Outreach"},
		"PhotosController has pages of its own": {"audience/x", "index", "--base", "Photos"},
		"without underscores":                   {"back_office/x", "index"},
		"name of the package's base":            {"sales/sales", "index"},
		"Leave out --base":                      {"sales/orders", "index", "--base", "Sales"},
		"billing/overview_controller.go already has the page at /billing": {"billing/dashboard", "show", "--root"},
		"Use show instead of index":                                       {"audience/x", "index", "--root"},
		"Use --member instead":                                            {"audience/x", "show", "--root", "--collection", "x:post"},
		"can't generate Shown: controllers already use":                   {"audience/x", "--from", "users", "--base", "Outreach", "--only", "index", "--member", "shown:get", "email"},
		"no Nope record":                                                  {"audience/x", "--from", "nopes", "--base", "Audience", "email"},
		"isn't a controller name":                                         {"../x", "index"},
	} {
		before := read(audience)
		if _, runErr := shop.grail(append([]string{"g", "controller"}, args...)...); runErr == nil || !strings.Contains(runErr.Error(), want) {
			t.Errorf("%v: %v", args, runErr)
		}
		if read(audience) != before {
			t.Errorf("%v: a refusal edited the package", args)
		}
	}

	// The pages of a table start from the package's base, and need the same sign-in.
	grail("g", "scaffold", "Order", "name:string")
	grail("db:prepare")
	mentions(t, grail("g", "controller", "audience/orders", "--from", "orders", "name", "--base", "Outreach", "--member", "approve:post", "--collection", "totals:get"),
		"POST   /audience/orders/{id}/approve", "GET    /audience/orders/totals")
	mentions(t, read(audience), "registerOrders(root, o)")
	mentions(t, read("web/controllers/audience/orders_controller.go"), "OutreachController: base", "domain/audienceorderform")
	mentions(t, read("web/audience_orders_test.go"), `client.NewSession().Get("/audience/orders", 302)`)
	grail("g", "controller", "teams/orders", "--from", "orders", "--only", "index,show", "name")
	test()
	// Go refuses a name that one file declares and another imports, so the command does too.
	for _, clash := range []struct{ dir, declared, imported, want string }{
		{"taken", "var ordersForms = 1", "", "already declares ordersForms"},
		{"named", "func namedorderform() {}", "", "declares namedorderform, but this controller imports"},
		{"imports", "var _ = registerOrders.Cut", `import registerOrders "strings"`, "imports a package as registerOrders"},
		{"paths", "func (*PathsController) DB() {}", "", "PathsController has its own DB"},
		{"shows", "func (*ShowsController) Show() {}", "", "ShowsController already has Show"},
		{"forms", "func (*FormsController) Form() {}", "", "FormsController has its own Form"},
		{"moves", "func (*MovesController) RedirectWithNotice() {}", "", "MovesController has its own RedirectWithNotice"},
	} {
		base := strings.ToUpper(clash.dir[:1]) + clash.dir[1:] + "Controller"
		write("web/controllers/"+clash.dir+"/base.go", "package "+clash.dir+"\n\nimport \"example.org/shop/web/controllers\"\n"+clash.imported+
			"\n\ntype "+base+" struct{ controllers.ApplicationController }\n\n"+clash.declared+"\n")
		if _, runErr := shop.grail("g", "controller", clash.dir+"/orders", "--from", "orders", "name"); runErr == nil || !strings.Contains(runErr.Error(), clash.want) {
			t.Errorf("%s: %v", clash.dir, runErr)
		}
		if matches, globErr := filepath.Glob(filepath.Join(shop.app.dir, "web/controllers", clash.dir, "orders*")); globErr != nil || len(matches) > 0 {
			t.Error("a refusal wrote files", matches, globErr)
		}
	}

	for want, args := range map[string][]string{
		"--base":    {"audience/x", "index", "--base"},
		"--under":   {"audience/x", "--from", "orders", "--under"},
		"--from":    {"audience/x", "--only", "index"},
		"usage":     {"audience/x", "--nope"},
		"broken.go": {"broken/x", "index"},
		"Nested":    {"audience/x", "--from", "orders", "--base", "Nested", "name"},
	} {
		write("web/controllers/broken/broken.go", "package")
		if _, runErr := shop.grail(append([]string{"g", "controller"}, args...)...); runErr == nil || !strings.Contains(runErr.Error(), want) {
			t.Errorf("%v: %v", args, runErr)
		}
	}
	if err := os.RemoveAll(filepath.Join(shop.app.dir, "web/controllers/broken")); err != nil {
		t.Fatal(err)
	}
	// An embedded field hides a promoted one just the same.
	const hidden = "web/controllers/hidden/base.go"
	write(hidden, "package hidden\n\nimport \"example.org/shop/web/controllers\"\n\ntype Paths string\n\ntype HiddenController struct {\n\tcontrollers.ApplicationController\n\tPaths\n}\n")
	for _, args := range [][]string{nil, {"--base", "Hidden"}} {
		args = append([]string{"g", "controller", "hidden/orders", "--from", "orders", "name"}, args...)
		if _, runErr := shop.grail(args...); runErr == nil || !strings.Contains(runErr.Error(), "HiddenController has its own Paths") {
			t.Error(args, runErr)
		}
	}
	// The base's own heading stays, however it has it.
	write("web/controllers/headed/base.go", "package headed\n\nimport \"example.org/shop/web/controllers\"\n\ntype Heading int\n\ntype HeadedController struct {\n\tcontrollers.ApplicationController\n\tHeading\n}\n")
	grail("g", "controller", "headed/orders", "--from", "orders", "name")
	grail("g", "controller", "headed/others", "--from", "orders", "name", "--base", "Headed")
	// These names don't matter to pages without forms or a parent.
	write("web/controllers/plainly/base.go", "package plainly\n\nimport \"example.org/shop/web/controllers\"\n\ntype PlainlyController struct{ controllers.ApplicationController }\n\nfunc (*PlainlyController) New() {}\n\nfunc (*PlainlyController) Form() {}\n\nfunc errors() {}\n\nfunc record() {}\n\nvar _, _ = errors, record\n")
	mentions(t, grail("g", "controller", "plainly/orders", "--from", "orders", "--only", "index,show", "name"), "web/controllers/plainly doesn't register its own routes yet")

	// A filter that leaves pages open says nothing about which ones a new controller has.
	const application = "web/controllers/application_controller.go"
	closed := read(application)
	edit(application, `Name: "sign_in",`, `Name: "sign_in", Except: []string{"Index"},`)
	grail("g", "controller", "open/orders", "--from", "orders", "name")
	if strings.Contains(read("web/open_orders_test.go"), "NewSession") {
		t.Error("expects an open page to need sign-in")
	}
	shop.run("go", "test", "./web", "-run", "TestOpenOrders")
	write(application, closed)
	if err := os.Remove(filepath.Join(shop.app.dir, "web/open_orders_test.go")); err != nil {
		t.Fatal(err)
	}

	// A package's only base needs no --base, and is spelled the way the package does.
	const support = "web/controllers/support/api_controller.go"
	write(support, "package support\n\nimport (\n\t\"example.org/shop/web/controllers\"\n\t\"github.com/mbriggs/grail/web\"\n)\n\ntype ApiController struct{ controllers.ApplicationController }\n\nfunc Register(root web.Routes, app controllers.ApplicationController) {\n\t// grail:controllers\n\tbase := ApiController{app}\n\tregisterDesk(root, base)\n}\n\nfunc registerDesk(web.Routes, ApiController) {}\n")
	early := read(support)
	mentions(t, grail("g", "controller", "support/tickets", "index"), "Add a call to registerTickets(root web.Routes, base ApiController)", "once the ApiController exists")
	grail("g", "controller", "support/calls", "index", "--base", "API")
	const plain = "web/controllers/plain/base.go"
	write(plain, "package plain\n\nimport \"example.org/shop/web/controllers\"\n\ntype Base struct{ controllers.ApplicationController }\n")
	mentions(t, grail("g", "controller", "plain/tickets", "index"), "makes a Base and calls registerTickets(root, base)")
	mentions(t, grail("g", "controller", "plain/calls", "index", "--base", "Base"), "makes a Base and calls registerCalls(root, base)")
	if read(support) != early {
		t.Error("added a controller above its base")
	}
	shop.run("go", "vet", "./web/...")
	// Pages that need no sign-in get no test that expects it.
	grail("g", "controller", "shelf/books", "index")
	// One public controller doesn't make its neighbours public.
	const books = "web/controllers/shelf/books_controller.go"
	write(books, read(books)+"\nfunc (*BooksController) Filters() web.Filters[*BooksController] {\n\treturn web.Filters[*BooksController]{{Skip: \"sign_in\"}}\n}\n")
	grail("g", "controller", "shelf/loans", "index")
	mentions(t, read("web/shelf_loans_test.go"), `guest.Get("/shelf/loans", 302)`)
	const shelf = "web/controllers/shelf/shelf_controller.go"
	write(shelf, read(shelf)+"\nfunc (*ShelfController) Filters() web.Filters[*ShelfController] {\n\treturn web.Filters[*ShelfController]{{Skip: \"sign_in\"}}\n}\n")
	grail("g", "controller", "shelf/maps", "index")
	if strings.Contains(read("web/shelf_maps_test.go"), "guest") {
		t.Error("expects a public page to need sign-in")
	}
	shop.run("go", "test", "./web", "-run", "TestShelfMaps")
	write("web/shelf_books_test.go", "package web_test\n")
	write("web/shelf_loans_test.go", "package web_test\n")

	// The generated tests notice a route that is gone and a page that needs no sign-in.
	registered := read(billing)
	edit(billing, "\tregisterRefunds(root, base)\n", "")
	if got, testErr := command("go", "test", "./web"); testErr == nil || !strings.Contains(got, "/billing/refunds/new returned 404") {
		t.Errorf("missed a route that is gone: %s", got)
	}
	write(billing, registered+"\nfunc (*BillingController) Filters() web.Filters[*BillingController] {\n\treturn web.Filters[*BillingController]{{Skip: \"sign_in\"}}\n}\n")
	if got, testErr := command("go", "test", "./web"); testErr == nil || !strings.Contains(got, "returned 200, want 302") {
		t.Errorf("missed a public page: %s", got)
	}
}

// An application that arranges its own routes connects a new package itself. The
// generator then finds that call, in whichever file of web it is.
func TestPackageControllerWithOwnRoutes(t *testing.T) {
	t.Parallel()
	shop := newGeneratedShop(t)
	shop.write("web/resources.go", "")
	if err := sourceRoot(t, shop.app.dir).Remove("web/resources.go"); err != nil {
		t.Fatal(err)
	}
	const routes = "package web\n\nimport (\n\t\"net/http\"\n\n\t\"github.com/mbriggs/grail/record\"\n)\n\nfunc Routes(db record.DB) (http.Handler, error) {\n\tmux := http.NewServeMux()\n\treturn mux, nil\n}\n"
	shop.write("web/routes.go", routes)
	mentions(t, shop.generate("g", "controller", "billing/invoices", "index"), "billing.Register(web.NewRoutes(mux), app)", "No test was written")
	mentions(t, shop.generate("g", "controller", "billing/refunds", "index"), "No file in web calls this package's Register")
	if shop.read("web/routes.go") != routes {
		t.Error("edited the application's own routes")
	}
	shop.write("web/areas.go", "package web\n\nimport \"example.org/shop/web/controllers/billing\"\n\nvar areas = func() { billing.Register(nil, app) }\n")
	if out := shop.generate("g", "controller", "billing/totals", "index"); strings.Contains(out, "No file in web") {
		t.Error("missed the call in areas.go", out)
	}
	mentions(t, shop.read("web/billing_totals_test.go"), `client.Get("/billing/totals", 200)`)
}
