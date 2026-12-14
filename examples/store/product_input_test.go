package main

import (
	"errors"
	"net/url"
	"testing"

	"grail/examples/store/inventory"
	"grail/examples/store/web"
	"grail/model"
)

// Drive the same edits through the browser and the Go operation. Each product
// has one subscriber, so an accidental restock also leaves a durable job.
func TestProductInputPaths(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	b := browser{handler: web.Routes(db)}
	input := inventory.ProductInput{Name: "Tea"}
	for range 2 {
		p, err := input.Save(ctx, db, 0)
		check(t, err)
		check(t, inventory.Subscribe(ctx, db, p.ID, "buyer@example.org"))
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
		_, err := input.SaveIfCurrent(ctx, db, 2, 0)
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
			p, err := inventory.Products.Find(ctx, db, id)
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
