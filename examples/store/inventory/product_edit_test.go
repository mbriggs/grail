package inventory

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"slices"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestProductEditInputHistories(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	records := pg.Open(db)
	selection := params.Permit(Products.Name, Products.InventoryCount)
	run := testcases.Expect(t, 48)
	for _, name := range []struct{ raw, effective, code string }{
		{"", "Tea", ""}, {"null", "Tea", "cast"}, {"42", "Tea", "cast"}, {`"  "`, "", "blank"}, {`" Tea "`, "Tea", ""}, {`" Coffee "`, "Coffee", ""},
	} {
		for _, count := range []struct {
			raw       string
			code      string
			effective int32
		}{
			{raw: "", effective: 2, code: ""}, {raw: "null", effective: 2, code: "cast"}, {raw: `"bad"`, effective: 2, code: "cast"}, {raw: "2147483648", effective: 2, code: "cast"}, {raw: "0", effective: 0, code: ""}, {raw: "2", effective: 2, code: ""}, {raw: "4", effective: 4, code: ""}, {raw: "-1", effective: -1, code: "invalid"},
		} {
			run("name="+name.raw+"/count="+count.raw, func(t *testing.T) {
				old, err := (ProductInput{Name: "Tea", InventoryCount: 2}).Save(ctx, records, 0)
				if err != nil {
					t.Fatal(err)
				}
				object := map[string]json.RawMessage{"id": []byte("999"), "lock_version": []byte("11")}
				if name.raw != "" {
					object["name"] = []byte(name.raw)
				}
				if count.raw != "" {
					object["inventory_count"] = []byte(count.raw)
				}
				row, err := selection.ApplyJSON(old, object)
				// A failed cast yields the untouched record. Only complete casts reach
				// the domain operation, which checks both effective values.
				var want []string
				if name.code == "cast" {
					want = append(want, "name:cast")
				}
				if count.code == "cast" {
					want = append(want, "inventory_count:cast")
				}
				if name.raw == "" && count.raw == "" {
					want = append(want, ":missing")
				}
				var in ProductInput
				if len(want) > 0 {
					if err == nil || row.ID != old.ID || row.revision != old.revision || Products.Diff(&old, &row).Any() {
						t.Fatal("partial assignment", row)
					}
				} else {
					if err != nil || row.ID != old.ID || row.LockVersion != old.LockVersion {
						t.Fatal(row, err)
					}
					if name.code != "" {
						want = append(want, "name:"+name.code)
					}
					if count.code != "" {
						want = append(want, "inventory_count:"+count.code)
					}
					in = ProductInput{Name: row.Name, InventoryCount: row.InventoryCount}
				}
				_, err = PatchProduct(ctx, records, old.ID, old.LockVersion, func(locked Product) (Product, error) {
					return selection.ApplyJSON(locked, object)
				})
				var got []string
				if err != nil {
					var issues model.Errors[Product]
					if !errors.As(err, &issues) {
						t.Fatal(err)
					}
					for issue := range issues.All() {
						got = append(got, issue.Field+":"+issue.Code)
					}
				}
				if !slices.Equal(got, want) {
					t.Fatalf("issues %v, want %v", got, want)
				}
				saved, err := Products.Find(ctx, records, old.ID)
				if err != nil {
					t.Fatal(err)
				}
				if len(want) != 0 {
					if Products.Diff(&old, &saved).Any() {
						t.Fatal("invalid edit persisted", saved)
					}
					return
				}
				var changed []string
				if name.effective != "Tea" {
					changed = append(changed, "name")
				}
				if count.effective != 2 {
					changed = append(changed, "inventory_count")
				}
				version := old.LockVersion
				if len(changed) > 0 {
					version++
				}
				if saved.Name != name.effective || saved.InventoryCount != count.effective || saved.LockVersion != version {
					t.Fatalf("saved %v, want %q count %d version %d", saved, name.effective, count.effective, version)
				}
				proposal := in.apply(old)
				if names := Products.Changes(proposal).Names(); !slices.Equal(names, changed) {
					t.Fatalf("changed %v, want %v", names, changed)
				}
			})
		}
	}
}

func TestProductEditCommit(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	records := pg.Open(db)
	old, err := Products.Create(ctx, records, Products.Name.Set(" Tea "), Products.InventoryCount.Set(0))
	if err != nil {
		t.Fatal(err)
	}
	if subscribeErr := Subscribe(ctx, records, old.ID, "tea@example.org"); subscribeErr != nil {
		t.Fatal(subscribeErr)
	}
	stock := params.Permit(Products.InventoryCount)
	form := url.Values{"product[inventory_count]": {"4"}, "product[id]": {"999"}, "product[lock_version]": {"999"}}
	html, err := stock.Apply(old, form)
	if err != nil {
		t.Fatal(err)
	}
	api, err := stock.ApplyJSON(old, map[string]json.RawMessage{"inventory_count": []byte("4"), "id": []byte("999"), "lock_version": []byte("999")})
	trusted := old
	trusted.InventoryCount = 4
	if err != nil || Products.Diff(&trusted, &html).Any() || Products.Diff(&trusted, &api).Any() {
		t.Fatal(api, html, err)
	}
	form.Add("product[inventory_count]", "0")
	if _, applyErr := stock.Apply(old, form); applyErr == nil {
		t.Fatal("accepted duplicate")
	}
	// Partial edits preserve the locked name verbatim. A full ProductInput
	// would normalize it even though the request did not supply it.
	saved, err := PatchProduct(ctx, records, old.ID, old.LockVersion, func(row Product) (Product, error) {
		return stock.ApplyJSON(row, map[string]json.RawMessage{"inventory_count": []byte("4")})
	})
	if err != nil || saved.Name != " Tea " || saved.InventoryCount != 4 || saved.LockVersion != 1 || old.InventoryCount != 0 {
		t.Fatal(saved, old, err)
	}
	for _, stale := range []Product{api, trusted, old} {
		if _, err := Products.Save(ctx, records, stale); !errors.Is(err, record.ErrStale) {
			t.Fatal(err)
		}
	}
	for _, want := range []bool{true, false} {
		worked, err := pollRestock(ctx, records, RestockMailer{})
		if err != nil || worked != want {
			t.Fatal(worked, err)
		}
	}
}

func TestProductEditPresence(t *testing.T) {
	selection := params.Permit(Products.Name, Products.InventoryCount)
	old := Product{Name: " Tea ", InventoryCount: 2}
	form := url.Values{"product[inventory_count]": {"2"}}
	preview, err := selection.Apply(old, form)
	if err != nil || Products.Diff(&old, &preview).Any() || !selection.Supplied(form, Products.InventoryCount) || selection.Supplied(form, Products.Name) {
		t.Fatal(preview, err)
	}
	locked := Product{Name: "Coffee", InventoryCount: 4}
	next, err := selection.Apply(locked, form)
	if err != nil || next.Name != "Coffee" || next.InventoryCount != 2 || preview.Name != " Tea " {
		t.Fatal(next, preview, err)
	}
	form.Set("product[inventory_count]", "0")
	zero, err := selection.Apply(Product{Name: "Tea"}, form)
	if err != nil || zero.InventoryCount != 0 || !selection.Supplied(form, Products.InventoryCount) || selection.Supplied(form, Products.Name) || (ProductInput{Name: zero.Name}).Validate().Len() != 0 {
		t.Fatal(zero, err)
	}
}
