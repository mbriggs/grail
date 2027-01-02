package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/lint"
)

func TestLint(t *testing.T) {
	t.Parallel()
	c := cli{dir: t.TempDir()}
	write := func(name, src string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(c.path(name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.path(name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("vendor/bad.grail", "{{oops}}")
	write("views/body.html.grail", `<textarea>
{{ data.Body }}</textarea><textarea>prefix{{ data.Body }}</textarea>
<!-- <textarea>{{ data.Body }}</textarea> -->
<script>const example = "<textarea>{{ data.Body }}</textarea>"</script>`)
	write("body.text.grail", "<textarea>{{ data.Body }}</textarea>")
	write("views/count.html.grail", "{% if data.Count > 2 %}{% end %}")
	write("views/header.html.grail", `{% render "frame" do %}{% render "logo" %}{% end %}`)
	write("views/card.html.grail", `{%for item in data.Items%}{%if item.Name!=""&&len(item.Tags)>0%}{%view.Form(item) do |f|%}{{f.Input("}}")}}{%end%}{%else if !item.Hidden%}{%render "link",item%}{%end%}{%else%}empty{%end%}`)
	if err := c.run(t.Context(), []string{"lint"}); err != nil {
		t.Fatal(err)
	}
	bad := "{% for item in data.Items %}\n{% else %}✓{{item}}{% end %}\n{{len()}}"
	write("views/list.grail", bad)
	write("mail.text.grail", "{% view.Form() do %}{% end %}")
	err := c.run(t.Context(), []string{"lint", "."})
	for _, want := range []string{"list.grail:2:12: unknown name item", "list.grail:3:1: len expects one argument", "mail.text.grail:1:1: HTML block helpers"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q in %v", want, err)
		}
	}
	if got, err := os.ReadFile(c.path("views/list.grail")); err != nil || string(got) != bad {
		t.Fatalf("lint changed file: %q, %v", got, err)
	}
}

func TestLintBuffer(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		`<textarea{% if data.Bad %} required{% end %}>{{data.Body}}</textarea>`:                                 "newline after the opening textarea",
		`<TEXTAREA title="{{ view.Label("a>b") }}"{% if data.Bad %} required{% end %}>{{data.Body}}</TEXTAREA>`: "newline after the opening textarea",
		"{% if data.OK %}":                                          "missing end",
		"{% for data in data.Items %}{% end %}":                     "already in use",
		"{% for view in data.Items %}{% end %}":                     "invalid binding",
		"{{data.private}}":                                          "unexported",
		"{{data.Items[0]}}":                                         "unsupported expression",
		"{% if data.Count > 2.0 %}{% end %}":                        "unsupported comparison",
		"{% yield %}{% yield %}":                                    "duplicate yield",
		"{% for x in data.Items %}{% else if data.Show %}{% end %}": "unexpected else if",
	} {
		err := (cli{}).lint([]string{"--stdin-filename", "card.grail", "-"}, strings.NewReader(src))
		if err == nil || !strings.Contains(err.Error(), "card.grail:1:") || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %s, got %v", src, want, err)
		}
	}
}

func TestLintGo(t *testing.T) {
	t.Parallel()
	c := cli{dir: t.TempDir()}
	for path, src := range map[string]string{
		"web/nested/users.go":      "package users\nfunc show() { c.DB.QueryRow(ctx, query) }",
		"app/controllers/users.go": "package app\nconst query = `select name\nfrom users`",
		"views/card.go":            "package app\nfunc card() { tx.ExecContext(ctx, stmt) }",
		"user_view_helpers.go":     "package app\nconst stmt = \"UPDATE users SET name = ?\"",
		"domain/invalid.go":        "package domain\nfunc (",
		"card.grail":               "{{view.DB.Query(data.Statement)}}",
	} {
		if err := os.MkdirAll(filepath.Dir(c.path(path)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.path(path), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	err := c.run(t.Context(), []string{"lint"})
	for _, want := range []string{"nested/users.go:2:20: SQL", "controllers/users.go:2:15: SQL", "views/card.go:2:18: SQL", "user_view_helpers.go:2:14: SQL", "invalid.go:2:", "card.grail:1:1: SQL"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q in %v", want, err)
		}
	}
}

func TestLintGoBuffer(t *testing.T) {
	t.Parallel()
	for name, src := range map[string]string{
		"domain/users.go":   "package domain; func find() { db.Query(ctx, \"SELECT * FROM users\") }",
		"web/users_test.go": "package web; func setup() { db.Exec(\"DELETE FROM users\") }",
		"web/users.go": `package web
import models "github.com/mbriggs/grail/record"
// SELECT * FROM users
func list() {
	q := r.URL.Query().Get("q")
	users.Where(users.Name.Eq(q)).Query().All(ctx, c.DB)
	models.Exec(ctx, c.DB, statement)
	view.Label("Select a user from the list")
}`,
	} {
		if err := (cli{}).lint([]string{"--stdin-filename", name, "-"}, strings.NewReader(src)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	err := (cli{}).lint([]string{"--stdin-filename", "list.go", "-"}, strings.NewReader("package handlers\nfunc list() { db.QueryContext(ctx, stmt) }"))
	if err == nil || !strings.Contains(err.Error(), "list.go:2:18: SQL") {
		t.Errorf("expected SQL diagnostic, got %v", err)
	}
}

func TestLintApplication(t *testing.T) {
	t.Parallel()
	// Overlay a file in an existing application so the real generated types
	// and their embedded relation methods are available to the checker.
	c := cli{dir: "../../examples/store"}
	src := `package web
import (
 "context"
 "github.com/mbriggs/grail/arel"
 "github.com/mbriggs/grail/record"
 "github.com/mbriggs/grail/examples/store/inventory"
)
type ProductHelper struct{}
func (ProductHelper) Price(ctx context.Context, db record.DB) {
 inventory.Products.Count(ctx, db)
}
type Search struct{}
func (Search) Where() Search { return Search{} }
func list(ctx context.Context, db record.DB, ids []int64) {
 Search{}.Where()
 _ = arel.Raw[struct{}, int]([]string{"price"})
 q := inventory.Products.Where(inventory.Products.ID.Eq(1))
 q.Limit(1)
 for _, id := range ids {
  inventory.Products.Find(ctx, db, id)
  q.Sole(ctx, db)
  q.Exists(ctx, db)
  q.InBatches(ctx, db, record.BatchOptions[inventory.Product]{}, nil)
 }
 for _, id := range ids {
  //grail:ignore query-in-loop Keep each read separate for this example.
  inventory.Products.Find(ctx, db, id)
 }
 record.Transaction(ctx, db, func(tx record.Tx) (int,error) {
  q.All(ctx, tx)
  q.All(ctx, db)
  tx.Callbacks().AfterCommit(func() { q.All(ctx, db) })
  return 0,nil
 })
}`
	err := c.lint([]string{"--stdin-filename", "web/lint_example.go", "-"}, strings.NewReader(src))
	if err == nil {
		t.Fatal("missing application diagnostics")
	}
	for _, want := range []string{"SQL call Raw", "[view-database]", "[discarded-relation]", "[query-in-loop] Find ", "[query-in-loop] Sole ", "[query-in-loop] InBatches ", "[query-in-loop] Exists can issue a query per iteration; for conditions on the same rows, use record.Matches", "[transaction-escape]"} {
		if strings.Count(err.Error(), want) != 1 {
			t.Errorf("want exactly one %s in %v", want, err)
		}
	}
}

func TestLintDomain(t *testing.T) {
	t.Parallel()
	c := cli{dir: t.TempDir()}
	for path, src := range map[string]string{
		"grail.json": `{"records":[{"package":"billing","output":"billing/records.gen.go"},{"package":"main","output":"cmd/demo/queries.gen.go","tables":[]}]}`,
		"cmd/demo/main.go": `package main
 import "net/http"
 func serve(w http.ResponseWriter){}
 func main(){}`,
		"billing/pay.go": `package billing
import (
 h "net/http"
 "shop/web/controllers"
)
func pay(r *h.Request) { controllers.Handle(r) }
func notify(client *h.Client) {}`,
	} {
		if err := os.MkdirAll(filepath.Dir(c.path(path)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.path(path), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.run(t.Context(), []string{"lint", "cmd/demo/main.go"}); err != nil {
		t.Fatal(err)
	}
	err := c.run(t.Context(), []string{"lint", "billing/pay.go"})
	if err == nil || strings.Count(err.Error(), "[domain-dependency]") != 2 {
		t.Fatalf("want controller import and request parameter diagnostics, got %v", err)
	}
}

func lintLayout(t *testing.T, dir string, files map[string]string) error {
	t.Helper()
	base, err := filepath.Abs(filepath.Join("testdata/layout/web", dir))
	if err != nil {
		t.Fatal(err)
	}
	var sources []lint.Source
	overlay := map[string][]byte{}
	for name, code := range files {
		path := filepath.Join(base, name)
		overlay[path] = []byte(code)
		sources = append(sources, lint.Source{Path: name, Filename: path, Data: overlay[path]})
	}
	return lintGo(sources, overlay)
}

func TestLintFieldNames(t *testing.T) {
	t.Parallel()
	err := lintLayout(t, "controllers", map[string]string{"fields.go": `package controllers
import (
	"mime/multipart"
	"example.org/none"
	"github.com/mbriggs/grail/model"
)
type shared struct { Note string ` + "`form:\"note\"`" + ` }
type chosen int64
type input struct {
	shared
	Name *string ` + "`db:\"name\" form:\"title\"`" + `
	Shelf chosen ` + "`form:\"shelf_id\" json:\"shelf,omitempty\"`" + `
	Tags []string ` + "`form:\"tags\"`" + `
	Next *input ` + "`form:\"next\"`" + `
}
type untagged struct { Name string }
type note struct { Title string ` + "`json:\"title\"`" + `; Body string }
type nested struct { shared ` + "`json:\"shared\"`" + ` }
type unknown struct { none.Row; Name string ` + "`form:\"name\"`" + ` }
type words = model.Field[input, string]

const typo = words("titel")
var kind = model.Field[input, bool]("shelf_id")
var far = model.Field[input, string]("something_else")

var fine = []any{words("name"), words("title"), words("note"), model.Field[input, *string]("name"), model.Field[input, chosen]("shelf_id"),
	model.Field[untagged, string]("anything"), model.Field[nested, string]("note"), model.Field[input, bool]("_destroy"),
	model.Field[input, int64]("shelf"), model.Field[input, any]("shelf_id"), model.Field[input, string]("tags"),
	model.Field[note, string]("Body"), model.Field[input, *multipart.FileHeader]("photo"), model.Field[unknown, string]("from_row")}
var unfinished = model.Field("x")
func helper[T any](name string) any { return []any{model.Field[T, string]("anything"), words(name)} }
//grail:ignore unknown-field The page draws this one itself.
var drawn = words("drawn")
`})
	if err == nil || strings.Count(err.Error(), "[unknown-field]") != 3 {
		t.Fatal("expected three unknown fields, got", err)
	}
	for _, want := range []string{
		`controllers.input has no field tagged "titel". Did you mean "title"?`,
		`"shelf_id" of controllers.input is controllers.chosen, not bool`,
		`controllers.input has no field tagged "something_else"` + "\n",
	} {
		if !strings.Contains(err.Error()+"\n", want) {
			t.Errorf("no %q in %v", want, err)
		}
	}
}

func TestLintControllerLayout(t *testing.T) {
	t.Parallel()
	// Overlay a small application in this module so controller identity
	// comes from the real web package, including across package boundaries.
	err := lintLayout(t, "controllers", map[string]string{
		"application_controller.go": `package controllers
import framework "github.com/mbriggs/grail/web"
type ApplicationController struct { framework.Controller }`,
		"../misplaced.go": `package web
import "github.com/mbriggs/grail/cmd/grail/testdata/layout/web/controllers"
type PostsController struct { controllers.ApplicationController }
type NetworkController struct{}`,
		"users/avatars_controller.go": `package users
import "github.com/mbriggs/grail/cmd/grail/testdata/layout/web/controllers"
type BansController struct { controllers.ApplicationController }
type AvatarsController struct { controllers.ApplicationController }
func (*AvatarsController) Show() {}
type avatarInput struct{}
type NetworkController struct{}
type Profiles struct { controllers.ApplicationController }`,
		"users/helpers.go": `package users
func (AvatarsController) Destroy() {}
func (*avatarInput) Name() {}
func (*NetworkController) Reset() {}`,
	})
	if err == nil || strings.Count(err.Error(), "[controller-layout]") != 4 {
		t.Fatalf("expected four controller layout errors, got %v", err)
	}
	for _, want := range []string{"bans_controller.go", "ProfilesController", "AvatarsController.Destroy", "web/controllers/posts_controller.go"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %s in %v", want, err)
		}
	}
}

func TestLintControllerAliasReceiver(t *testing.T) {
	t.Parallel()
	err := lintLayout(t, "controllers/users", map[string]string{
		"avatars_controller.go": `package users
import "github.com/mbriggs/grail/web"
type AvatarsController struct { web.Controller }
type avatars = AvatarsController
func (*avatars) Show() {}`,
		"portraits.go": `package users
func (*avatars) Destroy() {}`,
	})
	if err == nil || strings.Count(err.Error(), "[controller-layout]") != 1 ||
		!strings.Contains(err.Error(), "move AvatarsController.Destroy to avatars_controller.go") {
		t.Fatalf("expected only the split method, got %v", err)
	}
}

func TestLintControllerModuleBoundary(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	child := filepath.Join(root, "plugin")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, "go.mod"), []byte("module plugin\n"), 0600); err != nil {
		t.Fatal(err)
	}
	files := []lint.Source{
		{Filename: filepath.Join(root, "admin", "posts.go")},
		{Filename: filepath.Join(child, "admin", "posts.go")},
		{Filename: filepath.Join(root, "web/controllers/posts_controller.go")},
	}
	checkControllerLocations(files)
	if !files[0].MisplacedController || files[1].MisplacedController || files[2].MisplacedController {
		t.Fatalf("only the outer application opted in: %+v", files)
	}
}

func TestLintControllerBuffer(t *testing.T) {
	t.Parallel()
	app := cli{dir: "../../examples/campfire"}
	err := app.lint([]string{"--stdin-filename", "admin_controller.go", "-"}, strings.NewReader(`package main
import "github.com/mbriggs/grail/web"
type AdminController struct{ web.Controller }`))
	if err == nil || !strings.Contains(err.Error(), "web/controllers/admin_controller.go") {
		t.Fatalf("controller outside web: %v", err)
	}
	c := cli{dir: "../../examples/campfire/web"}
	err = c.lint([]string{"--stdin-filename", "posts.go", "-"}, strings.NewReader(`package web
import "github.com/mbriggs/grail/web"
type PostsController struct{ web.Controller }`))
	if err == nil || !strings.Contains(err.Error(), "web/controllers/posts_controller.go") {
		t.Fatalf("misplaced controller: %v", err)
	}
	c.dir = filepath.Join(c.dir, "controllers", "rooms")
	err = c.lint([]string{"--stdin-filename", "query.go", "-"}, strings.NewReader(`package rooms
const query = "SELECT name FROM rooms"`))
	if err == nil || !strings.Contains(err.Error(), "SQL text belongs in the domain layer") {
		t.Fatalf("SQL in controller package: %v", err)
	}
}

func TestLintPartialLayout(t *testing.T) {
	t.Parallel()
	c := cli{dir: t.TempDir()}
	write := func(name, body string) {
		t.Helper()
		p := c.path("web/views/" + name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const file = "web/views/users/profiles/show.html.grail"
	const body = "{% render \"avatar\" %}\n{% render \"shared/nav\" %}"
	write("users/profiles/show.html.grail", body)
	write("users/profiles/avatar.html.grail", "photo")
	write("shared/nav.html.grail", "menu")
	write("shared/_nav.text.grail", "plain")
	write("shared/_nav.html.grail.bak", "backup")
	for _, args := range [][]string{{"web/views"}, {"--stdin-filename", file, "-"}} {
		err := c.lint(args, strings.NewReader(body))
		for _, want := range []string{"show.html.grail:1:1:", "users/profiles/_avatar.html.grail", "show.html.grail:2:1:", "shared/_nav.html.grail"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("%v: missing %q in %v", args, want, err)
			}
		}
	}
	// An ordinary page and a partial can share a name. Custom handlers
	// are registered in Go and only resolved when loading the view set.
	write("users/profiles/_avatar.html.grail", "photo")
	write("shared/_nav.html.card", "menu")
	if err := c.lint([]string{"web/views"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestLintChannelLayout(t *testing.T) {
	t.Parallel()
	err := lintLayout(t, "", map[string]string{
		"controllers/room_channel.go": `package controllers
import ac "github.com/mbriggs/grail/actioncable"
func roomChannel() (ac.Channel,error) {return ac.Channel{},nil}`,
		"channels/admin/presence_channel.go": `package admin
import ac "github.com/mbriggs/grail/actioncable"
type channel = ac.Channel
type connection struct{}
func (connection) presenceChannel() (channel,error) {return channel{},nil}
func (connection) typingNotificationsChannel() (channel,error) {return channel{},nil}
func helper() (channel,error) {return channel{},nil}
type Channel struct{}
func unrelatedChannel() (Channel,error) {return Channel{},nil}`,
	})
	if err == nil || strings.Count(err.Error(), "[channel-layout]") != 2 ||
		!strings.Contains(err.Error(), "web/channels/room_channel.go") ||
		!strings.Contains(err.Error(), "typing_notifications_channel.go") {
		t.Fatalf("expected misplaced room and typing channel errors, got %v", err)
	}
}

func TestLintBrokenPackage(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for file, data := range map[string]string{"go.mod": "module example.org/app\n", "broken.go": "package app\nvar x = missingName\n"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := (cli{dir: root}).lint([]string{"."}, nil); err == nil || !strings.Contains(err.Error(), "missingName") {
		t.Fatalf("missing type error: %v", err)
	}
}

// The message has the place of the declaration, then the place in the view.
func TestLintViewComparison(t *testing.T) {
	t.Parallel()
	name, err := filepath.Abs("../../internal/viewlint/testdata/shop/shop.go")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(name) //nolint:gosec // The path is this test's own.
	if err != nil {
		t.Fatal(err)
	}
	err = lintGo([]lint.Source{{Path: "shop.go", Filename: name, Data: data}}, map[string][]byte{name: data})
	if err == nil || !regexp.MustCompile(`(?m)^shop\.go:\d+:\d+: \[view-comparison\] views/items/bad_text\.html\.grail:1:1: can't compare \*string with ""`).MatchString(err.Error()) {
		t.Error(err)
	}
}

func TestLintUnloadedViews(t *testing.T) {
	t.Parallel()
	// Startup checks only the views it is given. Each name containing "lost"
	// is rendered without reaching a loader.
	err := lintLayout(t, "controllers", map[string]string{
		"application_controller.go": `package controllers
import (
	"context"
	"io/fs"
	"github.com/mbriggs/grail/web"
)
type ApplicationController struct { web.Controller; web.Paths; Files fs.FS }
func (c *ApplicationController) LoadViews(entries ...web.ViewBinding) {
	c.Views = web.MustLoadApplicationViews(c.Files, "", entries...)
}
func (c *ApplicationController) Index(context.Context) (string, error) { return "", nil }
func failed(c *ApplicationController, entry web.View[*ApplicationController, string]) web.Response {
	return web.Render(c, entry, "", 422)
}
func loadShared(c *ApplicationController) {
	c.LoadViews(elsewhere)
	install(c, typed)
}
func install(c *ApplicationController, entry web.View[*ApplicationController, string]) { c.LoadViews(entry) }`,
		"pages.go": `package controllers
import (
	"context"
	"net/http"
	"github.com/mbriggs/grail/cmd/grail/testdata/layout/web/controllers/users"
	"github.com/mbriggs/grail/web"
)
type row struct{}
type input struct{}
func find(*ApplicationController, context.Context, int64) (row, error) { return row{}, nil }
func fields(web.FormTarget, row, *http.Request) (web.Form[row], input) { return web.Form[row]{}, input{} }

var elsewhere = web.Page("elsewhere", (*ApplicationController).Index)
var elsewhereCopy = elsewhere
var lostSource = web.Page("lost_source", (*ApplicationController).Index)
var lostSourceCopy = lostSource
var Exported = web.Page("exported", (*ApplicationController).Index)
const typed web.View[*ApplicationController, string] = "typed.html.grail"
const lostFailure web.View[*ApplicationController, string] = "failure.html.grail"
//grail:ignore unloaded-view A plugin loads this one.
var plugin = web.Page("plugin", (*ApplicationController).Index)
var lostForms = web.FormPages("rows", find, fields)
var editOnly = web.FormPages("edits", find, fields)

func actions(c ApplicationController) web.Actions {
	index := web.Page("index", (*ApplicationController).Index)
	lost := web.Page("lost", (*ApplicationController).Index)
	plain := web.Page("decorated", (*ApplicationController).Index)
	decorated := plain.WithLayout("application")
	lostPlain := web.Page("lost_decorated", (*ApplicationController).Index)
	lostCopy := lostPlain.WithoutLayout()
	var plainCopy = plain
	lostGuest := web.Page("guest", (*ApplicationController).Index)
	lostGuest = lostGuest.WithLayout("guest")
	c.LoadViews(index, decorated, lostForms.New, editOnly.Edit)
	return web.BindActions(c, web.Methods[*ApplicationController]{
		Index: index.Run, Show: lost.Run, New: lostForms.New.Run, Edit: lostForms.Edit.Run,
		Custom: web.Custom[*ApplicationController]{
			"Plain": plain.Run, "PlainCopy": plainCopy.Run, "ElsewhereCopy": elsewhereCopy.Run, "LostSource": lostSourceCopy.Run, "Copy": lostCopy.Run, "Guest": lostGuest.Run, "Elsewhere": elsewhere.Run,
			"Exported": Exported.Run, "Plugin": plugin.Run, "EditOnly": editOnly.Edit.Run,
		},
	})
}
func reject(c *ApplicationController, ctx context.Context, f web.Form[row]) (web.Response, error) {
	if f.ID == 0 { return failed(c, lostFailure), nil }
	if f.ID == 2 { return web.Render(c, typed, "", 422), nil }
	if f.ID == 3 { copied := Exported; return copied.Run(c, ctx) }
	if f.ID == 4 { copied := users.Card; _, err := web.Renderer(c, copied)(""); return nil, err }
	return editOnly.Invalid(c, ctx, f)
}`,
		"users/cards.go": `package users
import "github.com/mbriggs/grail/web"
const Card web.View[struct{}, string] = "card.html.grail"`,
	})
	if err == nil {
		t.Fatal("unloaded views passed")
	}
	if strings.Count(err.Error(), "[unloaded-view]") != 6 {
		t.Errorf("expected six unloaded views, got %v", err)
	}
	for _, name := range []string{"lost", "lostPlain", "lostGuest", "lostSource", "lostFailure", "lostForms.Edit"} {
		if !strings.Contains(err.Error(), "[unloaded-view] "+name+" is rendered") {
			t.Errorf("missing %s in %v", name, err)
		}
	}
}
