package inventory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"grail/internal/testdb"
	"grail/record"
)

// The draft uses the generated revision. The remaining experiment is how
// to preserve explicit zero for an unknown database default.
type productRecord struct {
	Product
	stockSupplied bool
}

func loadedProduct(p Product) productRecord {
	snapshotProduct(&p)
	return productRecord{Product: p}
}

type productSelection struct{ formDefinition[Product] }

func (s productSelection) expect(values url.Values) (productRecord, error) {
	return s.cast(productRecord{Product: Products.New()}, values)
}

// Version is a precondition from the form the user saw. Re-reading the
// record just before casting can otherwise turn a stale edit into a success.
func (s productSelection) apply(p productRecord, values url.Values, expected int64) (productRecord, error) {
	if p.revision == nil || p.revision == &draftProduct || p.revision.LockVersion != expected {
		return productRecord{}, record.ErrStale
	}
	return s.cast(p, values)
}

func (s productSelection) cast(p productRecord, values url.Values) (productRecord, error) {
	params := scopedParams(values, p.formScope())
	var anyField, stock bool
	params.supplied = func(name string) {
		anyField = true
		stock = stock || name == "inventory_count"
	}
	input := cast(p.Product, params, s.fields...)
	if input.issues.Len() == 0 && !anyField {
		input.issues.AddBase("missing", "Expected product fields.")
	}
	if err := input.issues.Err(); err != nil {
		return productRecord{}, err
	}
	p.Product = input.row
	p.stockSupplied = p.revision == &draftProduct && stock
	return p, nil
}

func (p productRecord) save(ctx context.Context, db record.DB) (productRecord, error) {
	var saved Product
	var err error
	switch {
	case p.stockSupplied:
		saved, err = Products.Create(ctx, db, Products.Name.Set(p.Name), Products.InventoryCount.Set(p.InventoryCount))
	case p.revision == &draftProduct:
		saved, err = Products.Save(ctx, db, p.Product)
	default:
		saved, err = saveProductEdit(ctx, db, p.revision.ID, &p.revision.LockVersion, func(Product) Product { return p.Product })
	}
	if err != nil {
		return productRecord{}, err
	}
	return productRecord{Product: saved}, nil
}

func TestRevisionInput(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	if _, err := db.Exec(ctx, "ALTER TABLE products ALTER COLUMN inventory_count SET DEFAULT abs(-7)"); err != nil {
		t.Fatal(err)
	}
	all := productSelection{formFor(Products.Name, Products.InventoryCount)}
	stock := productSelection{formFor(Products.InventoryCount)}
	raw := url.Values{"product[name]": {"Tea"}, "product[id]": {"999"}, "product[lock_version]": {"999"}}
	draft, err := all.expect(raw)
	if err != nil {
		t.Fatal(err)
	}
	raw.Set("product[inventory_count]", "0")
	zero, err := all.expect(raw)
	if err != nil || draft.InventoryCount != zero.InventoryCount {
		t.Fatal(draft, zero, err)
	}
	raw.Set("product[inventory_count]", "9")
	tea, err := draft.save(ctx, db)
	if err != nil || tea.InventoryCount != 7 || tea.ID == 999 || tea.LockVersion != 0 {
		t.Fatal(tea, err)
	}
	zero.Name = "Coffee"
	coffee, err := zero.save(ctx, db)
	if err != nil || coffee.InventoryCount != 0 || coffee.Name != "Coffee" || coffee.stockSupplied {
		t.Fatal(coffee, err)
	}
	edit, err := stock.apply(coffee, raw, 0)
	if err != nil || edit.InventoryCount != 9 || edit.Name != "Coffee" || coffee.InventoryCount != 0 {
		t.Fatal(edit, coffee, err)
	}
	saved, err := edit.save(ctx, db)
	if err != nil || saved.LockVersion != 1 || saved.InventoryCount != 9 || Products.Diff(saved.revision, &saved.Product).Any() || !Products.Diff(edit.revision, &edit.Product).Changed(Products.InventoryCount) {
		t.Fatal(saved, edit, err)
	}
	if _, err := coffee.save(ctx, db); !errors.Is(err, record.ErrStale) {
		t.Fatalf("unchanged stale record: %v", err)
	}
	if _, err := edit.save(ctx, db); !errors.Is(err, record.ErrStale) {
		t.Fatalf("stale replay: %v", err)
	}
	if _, err := stock.apply(saved, raw, 0); !errors.Is(err, record.ErrStale) {
		t.Fatalf("stale browser with a fresh row: %v", err)
	}
	unchanged, err := stock.apply(saved, raw, 1)
	if err != nil || Products.Diff(unchanged.revision, &unchanged.Product).Any() {
		t.Fatal(unchanged, err)
	}
}

func TestRevisionInputPolicy(t *testing.T) {
	stock := productSelection{formFor(Products.InventoryCount)}
	old := loadedProduct(Product{ID: 4, Name: "Tea", InventoryCount: 12, LockVersion: 3})
	for _, raw := range []url.Values{
		nil, {"product[id]": {"4"}}, {"product[name]": {"Coffee"}}, {"inventory_count": {"0"}},
		{"product[inventory_count]": {"0", "1"}}, {"product[inventory_count]": {"bad"}},
	} {
		if _, err := stock.apply(old, raw, 3); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	raw := url.Values{"product[inventory_count]": {"<bad>"}, "product[name]": {"Coffee"}}
	mixed := cast(old.Product, scopedParams(raw, old.formScope()), Products.Name, Products.InventoryCount)
	if mixed.issues.Len() != 1 || mixed.row.Name != old.Name || mixed.row.InventoryCount != old.InventoryCount || len(mixed.values) != 0 {
		t.Fatal("partial edit escaped a failed cast", mixed)
	}
	view, _ := stock.bind(old.Product, "/products", old.ID, raw)
	if len(view.Fields) != 1 || view.Fields[0].Value != "<bad>" || view.Fields[0].Error == "" {
		t.Fatal(view)
	}
}

// Compare filtering and root presence before domain validation. Rails
// leaves the scalar text untouched. Grail additionally checks its Go type.
func TestRailsRevisionInput(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for the Action Controller comparison")
	}
	requests := []map[string]string{
		{}, {"id": "9"}, {"lock_version": "4"}, {"name": ""},
		{"name": "Tea", "id": "9"}, {"inventory_count": "0"},
		{"inventory_count": "7", "lock_version": "9", "name": "Coffee"},
	}
	data, err := json.Marshal(requests)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "ruby",
		"-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activemodel/lib"),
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
	params := productSelection{formFor(Products.Name, Products.InventoryCount)}
	var results []any
	for _, attrs := range requests {
		form := url.Values{}
		for k, v := range attrs {
			form.Set("product["+k+"]", v)
		}
		p, err := params.expect(form)
		if err != nil {
			results = append(results, nil)
			continue
		}
		results = append(results, []any{p.Name, p.InventoryCount, p.stockSupplied})
	}
	got, err := json.Marshal(results)
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(output)) {
		t.Fatalf("Grail %s (%v), Rails %s", got, err, output)
	}
}

func BenchmarkRevisionInput(b *testing.B) {
	old := loadedProduct(Product{ID: 7, Name: "Tea", InventoryCount: 2})
	params := productSelection{formFor(Products.Name, Products.InventoryCount)}
	form := url.Values{"product[name]": {"Coffee"}, "product[inventory_count]": {"0"}}
	for b.Loop() {
		proposed, err := params.apply(old, form, 0)
		if err != nil {
			b.Fatal(err)
		}
		_ = Products.Diff(proposed.revision, &proposed.Product)
	}
}
