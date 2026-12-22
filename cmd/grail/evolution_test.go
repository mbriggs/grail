package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/migrate"
)

// Run inventory jobs before the shop has users or a password mailer.
func startStock(t *testing.T, app, backend string, generate func(...string), edit func(string, string, string), copySource func(string, string)) {
	t.Helper()
	generate("g", "worker")
	generate("g", "scaffold", "Category", "name:string")
	generate("g", "scaffold", "Item", "name:string", "quantity:integer", "category:references", "lock_version:integer")
	id := "BIGSERIAL PRIMARY KEY"
	if backend == "sqlite" {
		id = "INTEGER PRIMARY KEY"
	}
	schema := strings.ReplaceAll(`CREATE TABLE deliveries (id KEY_TYPE, item_id BIGINT NOT NULL REFERENCES items(id));
 CREATE TABLE alerts (id KEY_TYPE, item_id BIGINT NOT NULL REFERENCES items(id));`, "KEY_TYPE", id)
	if backend == "sqlite" {
		schema = strings.ReplaceAll(schema, "BIGINT", "INTEGER")
	}
	if _, err := migrate.Create(filepath.Join(app, "db/migrate"), "stock_operations", schema, "DROP TABLE alerts; DROP TABLE deliveries;"); err != nil {
		t.Fatal(err)
	}
	copySource("inventory", "../domain/inventory.go")
	if backend == "sqlite" {
		edit("domain/inventory.go", `queues "github.com/mbriggs/grail/job"`, `queues "github.com/mbriggs/grail/job/sqlite"`)
	}
	edit(workerQueues, "import (", `import (
 "example.com/shop/domain"`)
	edit(workerQueues, "return job.Worker{}, nil", `stock, err := domain.LowStockPoll(db)
 if err != nil { return job.Worker{}, err }
 return job.Worker{Queues: []job.Poll{stock}}, nil`)
}

// The generated Item tests must still pass after authentication and another resource.
func evolveStock(t *testing.T, app, backend, webName string, edit func(string, string, string), copySource func(string, string)) {
	t.Helper()
	if _, err := migrate.Create(filepath.Join(app, "db/migrate"), "staff", "ALTER TABLE users ADD COLUMN staff INTEGER NOT NULL DEFAULT 0;", "ALTER TABLE users DROP COLUMN staff;"); err != nil {
		t.Fatal(err)
	}
	copySource("restock", "../domain/restock.go")
	source, err := readSource("testdata", "inventory_controller.go")
	if err != nil {
		t.Fatal(err)
	}
	_, methods, ok := strings.Cut(string(source), ")\n\n")
	if !ok {
		t.Fatal("missing item methods")
	}
	copySource("item_notify", "../domain/item/notify.go")
	if backend == "sqlite" {
		edit("domain/item/notify.go", `queues "github.com/mbriggs/grail/job"`, `queues "github.com/mbriggs/grail/job/sqlite"`)
		edit("domain/item/notify.go", "version int32", "version int64")
	}
	copySource("inventory_requests", "stock_test.go")
	copySource("inventory_worker", "../cmd/worker/queues_test.go")
	const ctrl = "web/controllers/items/items_controller.go"
	edit(ctrl, "import (", `import (
 "errors"
 "strconv"`)
	edit(ctrl, `web.FormPages("items", (*ItemsController).find, itemFields)`, `web.FormPagesWith("items", (*ItemsController).find, itemFields, (*ItemsController).editor)`)
	// Notify belongs to one save. It has no column for RecordForm to match.
	edit(ctrl, "import (", `import (
 "github.com/mbriggs/grail/params"`)
	edit(ctrl, "controllers.ApplicationController\n}", "controllers.ApplicationController\n notify bool\n}")
	edit(ctrl, "	f, in := itemFields(", `	if values := c.Request.PostForm["notify"]; id != 0 && len(values) > 0 {
		notify, err := params.Checkbox(values)
		if err != nil {
			return web.InvalidInput(err)
		}
		c.notify = notify
	}
	f, in := itemFields(`)
	edit(ctrl, "row, err := in.Save(ctx, c.DB, id, version)", `save := in.Save
	if c.notify {
		save = in.SaveAndNotify
	}
	row, err := save(ctx, c.DB, id, version)`)
	const form = "web/views/items/edit.html.grail"
	const box = `{% render "items/notify", data.Notify %}`
	edit(form, "</legend>", "</legend>\n"+box)
	edit(form, "<button>", box+"\n<button>")
	if err := os.WriteFile(filepath.Join(app, "web/views/items/_notify.html.grail"), []byte(`<div class="field">
	<input type="hidden" name="notify" value="0">
	<input type="checkbox" id="notify" name="notify" value="1"{% if data %} checked{% end %}>
	<label for="notify">Notify subscribers</label>
</div>
`), 0o600); err != nil {
		t.Fatal(err)
	}
	edit(ctrl, "func (c *ItemsController) Show(ctx context.Context, id int64) (domain.Item, error) {\n\treturn c.find(ctx, id)\n}", methods)
	edit(ctrl, `show := web.Page("items/show", web.WithID((*ItemsController).Show))`, "show := itemPage")
	edit(ctrl, "web.Methods[*ItemsController]{", `web.Methods[*ItemsController]{
 Custom: web.Custom[*ItemsController]{"Restock":web.WithID((*ItemsController).Restock)},`)
	edit("web/resources.go", webName+`.NewRoutes(mux).Resources(pathItems, "id", items.Actions(app, pathItems))`, `itemActions := items.Actions(app,pathItems)
 itemRoutes := `+webName+`.NewRoutes(mux).Resources(pathItems,"id",itemActions)
 itemRoutes.Member("POST","restock",itemActions.Custom("Restock"))`)
	const view = "web/views/items/show.html.grail"
	edit(view, "<dl>", `<turbo-frame id="stock"><dl>`)
	edit(view, "</dl>", `</dl><ol>{% for delivery in data.Deliveries %}<li>{{ delivery.ID }}</li>{% end %}</ol>
{% if data.CanRestock %}{{ view.ButtonTo("Restock", data.RestockPath, "POST") }}{% end %}
</turbo-frame>`)
}
