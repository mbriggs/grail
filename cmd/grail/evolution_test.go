package main

import (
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
	copySource("inventory_requests", "stock_test.go")
	copySource("inventory_worker", "../cmd/worker/queues_test.go")
	const ctrl = "web/controllers/items/items_controller.go"
	edit(ctrl, "import (", `import (
 "errors"
 "net/http"`)
	edit(ctrl, "_ domain.Item, f web.Form[domain.Item]) (web.Form[domain.Item], error) {", `current domain.Item, f web.Form[domain.Item]) (web.Form[domain.Item], error) {
	if f.ID != 0 {
		c.Heading = "Editing " + current.Name
	}`)
	// Notify belongs to one save. It has no column for RecordForm to match.
	edit("domain/item/input.go", "type Input struct {", "type Input struct {\n Notify bool // One save's choice, not a column.")
	edit(ctrl, "var itemFields = web.RecordForm", `func itemFields(target web.FormTarget, row domain.Item, r *http.Request) (web.Form[domain.Item], item.Input) {
	f, in := itemColumns(target, row, r)
	if target.ID != 0 {
		in.Notify = f.Checkbox("notify", "Notify subscribers", false)
	}
	return f, in
}

var itemColumns = web.RecordForm`)
	edit(ctrl, "row, err := in.Save(ctx, c.DB, id, version)", `save := in.Save
	if in.Notify {
		save = in.SaveAndNotify
	}
	row, err := save(ctx, c.DB, id, version)`)
	edit(ctrl, "func (c *ItemsController) Show(ctx context.Context, id int64) (domain.Item, error) {\n\trow, err := domain.Items.Where(domain.Items.ID.Eq(id)).Preload(domain.Items.Category).Take(ctx, c.DB)\n\tif err != nil {\n\t\treturn domain.Item{}, err\n\t}\n\treturn *row, nil\n}", methods)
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
