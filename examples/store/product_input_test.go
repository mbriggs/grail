package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/web/webtest"
)

// Drive the same edits through the browser and the Go operation. Each product
// has one subscriber, so an accidental restock also leaves a durable job.
func TestProductInputPaths(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	b := browser{handler: web.Routes(records)}
	input := inventory.ProductInput{Name: "Tea"}
	for range 2 {
		p, err := input.Save(ctx, records, 0)
		check(t, err)
		check(t, inventory.Subscribe(ctx, records, p.ID, "buyer@example.org"))
	}
	b.request(t, "GET", "/products/1/edit", nil, 200)
	for _, key := range []string{"product[name]", "product[inventory_count]"} {
		form := url.Values{
			"_method": {"PATCH"}, "version": {"0"},
			"product[name]": {"Coffee"}, "product[inventory_count]": {"5"},
		}
		form.Add(key, "2")
		b.request(t, "POST", "/products/1", form, 422)
	}
	for _, step := range []struct {
		name   string
		status int
	}{
		{"   ", 422},
		{"Tea\x00", 422},
		{"Tea\xff", 422},
		{"  茶  ", 303},
		{"Coffee", 409},
	} {
		form := url.Values{
			"_method": {"PATCH"}, "version": {"0"},
			"product[name]": {step.name}, "product[inventory_count]": {"1"},
			"product[id]": {"2"}, "product[lock_version]": {"1"},
		}
		b.request(t, "POST", "/products/1", form, step.status)
		input.Name, input.InventoryCount = step.name, 1
		_, err := input.SaveIfCurrent(ctx, records, 2, 0)
		switch step.status {
		case 422:
			var invalid model.Errors[inventory.Product]
			if !errors.As(err, &invalid) || invalid.Message(inventory.Products.Name) == "" {
				t.Fatalf("name %q: %v", step.name, err)
			}
		case 409:
			if !errors.Is(err, inventory.ErrStale) {
				t.Fatal(err)
			}
		default:
			check(t, err)
		}
		for _, id := range []int64{1, 2} {
			p, err := inventory.Products.Find(ctx, records, id)
			check(t, err)
			var jobs int
			check(t, db.QueryRow(ctx, `SELECT count(*) FROM grail_jobs.pending WHERE (payload->>'ProductID')::bigint=$1`, id).Scan(&jobs))
			if step.status == 422 {
				if p.Name != "Tea" || p.InventoryCount != 0 || p.LockVersion != 0 || jobs != 0 {
					t.Fatal(step, p, jobs)
				}
			} else if p.Name != "茶" || p.InventoryCount != 1 || p.LockVersion != 1 || jobs != 1 {
				t.Fatal(step, p, jobs)
			}
		}
	}
}

// Share the routes, template and database pool, but keep each browser's
// cookies, submitted text and optimistic lock version independent.
func TestProductFormRedisplay(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, os.DirFS("db/migrate"))
	records := pg.Open(db)
	handler := web.Routes(records)
	for i := range int32(8) {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			input := inventory.ProductInput{Name: fmt.Sprintf("Tea & %d", i), InventoryCount: 20 + i}
			row, err := input.Save(ctx, records, 0)
			check(t, err)
			path := fmt.Sprintf("/products/%d", row.ID)
			b := browser{handler: handler}
			initial := b.request(t, "GET", path+"/edit", nil, 200)
			webtest.AssertValue(t, initial, "product[name]", input.Name)
			webtest.AssertValue(t, initial, "product[inventory_count]", fmt.Sprint(20+i))
			if strings.Contains(initial.Body.String(), `aria-invalid="true"`) {
				t.Fatal(initial.Body.String())
			}
			raw := fmt.Sprintf("<bad-%d>", i)
			form := url.Values{
				"_method": {"PATCH"}, "version": {"0"},
				"product[name]": {fmt.Sprintf("Mint & %d", i)}, "product[inventory_count]": {raw},
				"product[lock_version]": {"forged-version"}, "password": {"hidden-secret"},
			}
			rejected := b.request(t, "POST", path, form, 422)
			webtest.AssertValue(t, rejected, "product[name]", form.Get("product[name]"))
			webtest.AssertValue(t, rejected, "product[inventory_count]", raw)
			body := rejected.Body.String()
			if editFields(t, body, path).Get("version") != "0" {
				t.Fatal("lost edit version")
			}
			for _, part := range []string{fmt.Sprintf(`value="Mint &amp; %d"`, i), fmt.Sprintf(`value="&lt;bad-%d&gt;"`, i), `aria-invalid="true"`} {
				if !strings.Contains(body, part) {
					t.Fatalf("missing %q in %s", part, body)
				}
			}
			if strings.Contains(body, raw) || strings.Contains(body, "forged-version") || strings.Contains(body, "hidden-secret") {
				t.Fatal(body)
			}
			current, err := inventory.Products.Find(ctx, records, row.ID)
			check(t, err)
			if inventory.Products.Diff(&row, &current).Any() {
				t.Fatal("invalid submission changed product", current)
			}
		})
	}
}

func TestStaleRestockForm(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p := inventory.Products
	old, err := (inventory.ProductInput{Name: "Tea"}).Save(ctx, records, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, records, old.ID, "tea@example.org"))
	path := fmt.Sprintf("/products/%d", old.ID)
	b := browser{handler: web.Routes(records)}
	b.request(t, "GET", path+"/edit", nil, 200)
	_, err = p.Update(ctx, records, old.ID, old.LockVersion, p.Name.Set("Green Tea"))
	check(t, err)
	form := url.Values{"_method": {"PATCH"}, "version": {"0"}, "product[name]": {"Green Tea"}}
	for _, n := range []string{"0", "5"} {
		form.Set("product[inventory_count]", n)
		b.request(t, "POST", path, form, 409)
	}
	if worked, deliverRestockErr := inventory.DeliverRestock(ctx, db); deliverRestockErr != nil || worked {
		t.Fatal(worked, deliverRestockErr)
	}
	form.Set("version", "1")
	b.request(t, "POST", path, form, 303)
	b.request(t, "POST", path, form, 409)
	saved, err := p.Find(ctx, records, old.ID)
	check(t, err)
	if saved.Name != "Green Tea" || saved.InventoryCount != 5 || saved.LockVersion != 2 {
		t.Fatal(saved)
	}
	for _, want := range []bool{true, false} {
		if worked, err := inventory.DeliverRestock(ctx, db); err != nil || worked != want {
			t.Fatal(worked, err)
		}
	}
}

// Measure a committed edit independently of the read-only index. Keep
// stock positive so the loop never enqueues restock notifications.
func BenchmarkProductEdit(b *testing.B) {
	ctx := b.Context()
	db := testdb.Postgres(b, os.DirFS("db/migrate"))
	records := pg.Open(db)
	input := inventory.ProductInput{Name: "Tea", InventoryCount: 1}
	product, err := input.Save(ctx, records, 0)
	if err != nil {
		b.Fatal(err)
	}
	id := product.ID
	b.ReportAllocs()
	for b.Loop() {
		input.InventoryCount = 3 - input.InventoryCount
		product, err = input.SaveIfCurrent(ctx, records, id, product.LockVersion)
		if err != nil || product.ID != id || product.InventoryCount != input.InventoryCount {
			b.Fatal(product, err)
		}
	}
	stored, err := inventory.Products.Find(ctx, records, id)
	if err != nil || stored.LockVersion != int64(b.N) || stored.InventoryCount != input.InventoryCount {
		b.Fatal(stored, err)
	}
}
