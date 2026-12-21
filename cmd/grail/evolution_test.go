package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/migrate"
)

// Extend the authenticated shop before generating another unrelated resource.
// The generated Item tests must still pass without edits.
func evolveStock(t *testing.T, app, backend, webName string, generate func(...string), edit func(string, string, string), copySource func(string, string)) {
	t.Helper()
	generate("g", "scaffold", "Category", "name:string")
	generate("g", "scaffold", "Item", "name:string", "quantity:integer", "category:references", "lock_version:integer")
	id := "BIGSERIAL PRIMARY KEY"
	if backend == "sqlite" {
		id = "INTEGER PRIMARY KEY"
	}
	schema := strings.ReplaceAll(`ALTER TABLE users ADD COLUMN staff INTEGER NOT NULL DEFAULT 0;
 CREATE TABLE deliveries (id KEY_TYPE, item_id BIGINT NOT NULL REFERENCES items(id));
 CREATE TABLE alerts (id KEY_TYPE, item_id BIGINT NOT NULL REFERENCES items(id));`, "KEY_TYPE", id)
	if backend == "sqlite" {
		schema = strings.ReplaceAll(schema, "BIGINT", "INTEGER")
	}
	if _, err := migrate.Create(filepath.Join(app, "db/migrate"), "stock_operations", schema, "DROP TABLE alerts; DROP TABLE deliveries; ALTER TABLE users DROP COLUMN staff;"); err != nil {
		t.Fatal(err)
	}
	copySource("inventory", "../domain/inventory.go")
	if backend == "sqlite" {
		edit("domain/inventory.go", `queues "github.com/mbriggs/grail/job"`, `queues "github.com/mbriggs/grail/job/sqlite"`)
	}
	source, err := readSource("testdata", "inventory_controller.go")
	if err != nil {
		t.Fatal(err)
	}
	_, methods, ok := strings.Cut(string(source), ")\n\n")
	if !ok {
		t.Fatal("missing item methods")
	}
	copySource("inventory_requests", "stock_test.go")
	copySource("inventory_worker", "../cmd/worker/queues_test.go")
	edit("cmd/worker/main.go", "return job.Worker{Queues: []job.Poll{resets}}, nil", `stock, err := domain.LowStockPoll(db)
 if err != nil { return job.Worker{}, err }
 return job.Worker{Queues: []job.Poll{resets, stock}}, nil`)
	const ctrl = "web/controllers/items/items_controller.go"
	edit(ctrl, "import (", `import (
 "errors"
 "strconv"`)
	edit(ctrl, `web.FormPages("items", (*ItemsController).find, itemFields)`, `web.FormPagesWith("items", (*ItemsController).find, itemFields, (*ItemsController).editor)`)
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
