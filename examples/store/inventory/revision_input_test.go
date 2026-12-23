package inventory

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestRevisionInput(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	records := pg.Wrap(db)
	if _, err := db.Exec(ctx, "ALTER TABLE products ALTER COLUMN inventory_count SET DEFAULT abs(-7)"); err != nil {
		t.Fatal(err)
	}
	selection := params.Permit(Products.Name, Products.InventoryCount)
	for _, stock := range []bool{false, true} {
		raw := url.Values{"product[name]": {"Tea"}, "product[id]": {"999"}, "product[lock_version]": {"999"}}
		if stock {
			raw.Set("product[inventory_count]", "0")
		}
		draft, err := selection.Apply(Products.New(), raw)
		if err != nil || draft.InventoryCount != 0 || selection.Supplied(raw, Products.InventoryCount) != stock {
			t.Fatal(draft, err)
		}
		// An explicit zero overrides the database default. The value alone
		// cannot distinguish it from omission after casting.
		fields := record.Row[Product]{Products.Name.Set(draft.Name)}
		if selection.Supplied(raw, Products.InventoryCount) {
			fields = append(fields, Products.InventoryCount.Set(draft.InventoryCount))
		}
		raw.Set("product[inventory_count]", "9")
		saved, err := Products.Create(ctx, records, fields...)
		want := int32(7)
		if stock {
			want = 0
		}
		if err != nil || saved.ID == 999 || saved.LockVersion != 0 || saved.InventoryCount != want || Products.Changes(saved).Any() {
			t.Fatal(saved, err)
		}
		edited, err := selection.Apply(saved, raw)
		if err != nil || !Products.Changes(edited).Changed(Products.InventoryCount) || saved.InventoryCount != want {
			t.Fatal(edited, err)
		}
		current, err := Products.Save(ctx, records, edited)
		if err != nil || current.InventoryCount != 9 || current.LockVersion != 1 || Products.Changes(current).Any() {
			t.Fatal(current, err)
		}
		for _, stale := range []Product{saved, edited} {
			if _, err := Products.Save(ctx, records, stale); !errors.Is(err, record.ErrStale) {
				t.Fatalf("stale save: %v", err)
			}
		}
	}
}

func TestRevisionInputPolicy(t *testing.T) {
	stock := params.Permit(Products.InventoryCount)
	old := Product{ID: 4, Name: "Tea", InventoryCount: 12, LockVersion: 3}
	for _, raw := range []url.Values{
		nil, {"product[id]": {"4"}}, {"product[name]": {"Coffee"}}, {"inventory_count": {"0"}},
		{"product[inventory_count]": {"0", "1"}}, {"product[inventory_count]": {"bad"}},
	} {
		if _, err := stock.Apply(old, raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	raw := url.Values{"product[inventory_count]": {"<bad>"}, "product[name]": {"Coffee"}}
	mixed, err := params.Permit(Products.Name, Products.InventoryCount).Apply(old, raw)
	if err == nil || Products.Diff(&old, &mixed).Any() {
		t.Fatal("partial edit escaped a failed cast", mixed, err)
	}
	raw.Set("restock[inventory_count]", "0")
	restock := stock.WithRoot("restock")
	edited, err := restock.Apply(old, raw)
	if err != nil || edited.InventoryCount != 0 || edited.Name != old.Name || restock.Supplied(raw, Products.Name) {
		t.Fatal(edited, err)
	}
}

// Compare filtering and root presence before domain validation. Rails
// leaves the scalar text untouched. Grail additionally checks its Go type.
func TestRailsRevisionInput(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	requests := []map[string]string{
		{}, {"id": "9"}, {"lock_version": "4"}, {"name": ""},
		{"name": "Tea", "id": "9"}, {"inventory_count": "0"},
		{"inventory_count": "7", "lock_version": "9", "name": "Coffee"},
	}
	data, err := json.Marshal(requests)
	if err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activemodel/lib"),
		"-I"+filepath.Join(root, "actionpack/lib"), "-ractive_support", "-raction_controller", "-rjson", "-e", `
puts JSON.generate(JSON.parse(STDIN.read).map do |attrs|
  p = ActionController::Parameters.new(product: attrs).expect(product: [:name, :inventory_count])
  [p[:name].to_s, p[:inventory_count].to_i, p.key?(:inventory_count)]
rescue ActionController::ParameterMissing
  nil
end)`)
	cmd.Stdin = bytes.NewReader(data)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(output))
	}
	selection := params.Permit(Products.Name, Products.InventoryCount)
	var results []any
	for _, attrs := range requests {
		form := url.Values{}
		for k, v := range attrs {
			form.Set("product["+k+"]", v)
		}
		p, applyErr := selection.Apply(Products.New(), form)
		if applyErr != nil {
			results = append(results, nil)
			continue
		}
		results = append(results, []any{p.Name, p.InventoryCount, selection.Supplied(form, Products.InventoryCount)})
	}
	got, err := json.Marshal(results)
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(output)) {
		t.Fatalf("Grail %s (%v), Rails %s", got, err, output)
	}
}

func BenchmarkRevisionInput(b *testing.B) {
	old := Product{ID: 7, Name: "Tea", InventoryCount: 2}
	snapshotProduct(&old)
	selection := params.Permit(Products.Name, Products.InventoryCount)
	form := url.Values{"product[name]": {"Coffee"}, "product[inventory_count]": {"0"}}
	for b.Loop() {
		proposed, err := selection.Apply(old, form)
		if err != nil {
			b.Fatal(err)
		}
		_ = Products.Changes(proposed)
	}
}
