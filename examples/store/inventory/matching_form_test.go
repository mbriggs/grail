package inventory

import (
	"context"
	"errors"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"grail/internal/testdb"
	"grail/model"
	"grail/record"
)

// D2 experiment for exact-match forms. A transport supplies only the
// requested values. The result never stores the request or its raw values.
type formParams struct {
	read     func(string) []string
	display  func(name, kind, value string)
	supplied func(string)
}

func scopedParams(form url.Values, scope string) formParams {
	return formParams{read: func(name string) []string { return form[scope+"["+name+"]"] }}
}

// The name can be generated. The default permissions live in application
// code, so regenerating a schema cannot widen an existing form.
func (Product) formScope() string { return "product" }
func (Product) formFields() []model.Attribute[Product] {
	return []model.Attribute[Product]{Products.Name, Products.InventoryCount}
}

type formRow[T any] interface {
	castFormField(*permittedParams[T], model.Attribute[T], formParams)
	formScope() string
}

func bind[T interface {
	formRow[T]
	formFields() []model.Attribute[T]
}](row T, form url.Values) permittedParams[T] {
	return bindOnly(row, form, row.formFields()...)
}

// An empty explicit policy must stay empty, even on a row with defaults.
func bindOnly[T formRow[T]](row T, form url.Values, fields ...model.Attribute[T]) permittedParams[T] {
	return cast(row, scopedParams(form, row.formScope()), fields...)
}

type permittedParams[T any] struct {
	row      T
	fields   []model.Attribute[T]
	messages map[string]string
	values   record.Row[T]
	issues   model.Errors[T]
}

func cast[T interface {
	castFormField(*permittedParams[T], model.Attribute[T], formParams)
}](old T, params formParams, fields ...model.Attribute[T]) permittedParams[T] {
	input := permittedParams[T]{row: old, fields: slices.Clone(fields)}
	seen := make(map[string]bool, len(fields))
	for _, field := range fields {
		name := field.FieldName(nil)
		if seen[name] {
			input.issues.AddCode(field, "duplicate", "Field permitted twice.")
			continue
		}
		seen[name] = true
		old.castFormField(&input, field, params)
	}
	if input.issues.Len() > 0 {
		input.row = old
		input.values = nil
	}
	return input
}

type formColumn[T, V any] interface {
	model.TypedField[T, V]
	record.Writable[T, V]
}

func castValue[T, V any](input *permittedParams[T], col formColumn[T, V], dst *V, params formParams, kind string, parse func(string) (V, error), format func(V) string) {
	name := col.FieldName(nil)
	raw := params.read(name)
	if params.display != nil {
		value := format(*dst)
		if len(raw) > 0 {
			value = raw[0]
		}
		params.display(name, kind, value)
	}
	parsed := formField(raw, parse)
	value := checkField(&input.issues, col, *dst, parsed)
	if value.state != present {
		return
	}
	*dst = value.value
	if params.supplied != nil {
		params.supplied(name)
		return
	}
	input.values = append(input.values, col.Set(value.value))
}

func parseName(s string) (string, error) { return s, nil }
func parseStock(s string) (int32, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	return int32(n), err
}

// Stand-in for the generated part. Exact column matching rejects forged
// field types with the same SQL name and fields without an input codec.
func (p Product) castFormField(input *permittedParams[Product], field model.Attribute[Product], params formParams) {
	switch field {
	case Products.Name:
		castValue(input, Products.Name, &input.row.Name, params, "text", parseName, func(s string) string { return s })
	case Products.InventoryCount:
		castValue(input, Products.InventoryCount, &input.row.InventoryCount, params, "integer", parseStock, func(n int32) string { return strconv.FormatInt(int64(n), 10) })
	default:
		input.issues.AddCode(field, "unsupported", "Field cannot be submitted.")
	}
}

func insertCast(ctx context.Context, db record.DB, input permittedParams[Product]) (Product, error) {
	if err := input.issues.Err(); err != nil {
		return Product{}, err
	}
	return Products.Create(ctx, db, input.values...)
}

// expected is the version the browser saw, independent of the row loaded
// by the controller. Never let the submitted version become an assignment.
func updateCast(ctx context.Context, db record.DB, current Product, input permittedParams[Product], expected int64) (Product, error) {
	if err := input.issues.Err(); err != nil {
		return Product{}, err
	}
	if current.LockVersion != expected {
		return Product{}, record.ErrStale
	}
	return saveProductEdit(ctx, db, current.ID, &expected, func(Product) Product { return input.row })
}

// Only the two scalar columns decoded above can occur here.
func editFields(values record.Row[Product]) func(*Product) record.Row[Product] {
	return func(old *Product) record.Row[Product] {
		return slices.DeleteFunc(slices.Clone(values), func(a record.Assignment[Product]) bool {
			return a.Name() == "name" && a.Value() == old.Name || a.Name() == "inventory_count" && a.Value() == old.InventoryCount
		})
	}
}

func TestMatchingForm(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	if _, err := db.Exec(ctx, "ALTER TABLE products ALTER COLUMN inventory_count SET DEFAULT 7"); err != nil {
		t.Fatal(err)
	}
	p := Products
	form := url.Values{"product[name]": {"Tea"}, "product[id]": {"999"}, "product[lock_version]": {"999"}}
	input := bind(Product{}, form)
	tea, err := insertCast(ctx, db, input)
	if err != nil || tea.ID == 999 || tea.Name != "Tea" || tea.InventoryCount != 7 || tea.LockVersion != 0 {
		t.Fatal(tea, err)
	}
	form.Set("product[inventory_count]", "0")
	form.Set("product[name]", "Coffee")
	coffee, err := insertCast(ctx, db, bind(Product{}, form))
	if err != nil || coffee.InventoryCount != 0 || coffee.ID == tea.ID {
		t.Fatal(coffee, err)
	}
	edit := bindOnly(tea, form, p.InventoryCount)
	form.Set("product[inventory_count]", "9")
	saved, err := updateCast(ctx, db, tea, edit, tea.LockVersion)
	if err != nil || saved.ID != tea.ID || saved.Name != "Tea" || saved.InventoryCount != 0 || saved.LockVersion != 1 || tea.InventoryCount != 7 {
		t.Fatal(saved, err)
	}
	if _, err := updateCast(ctx, db, tea, edit, tea.LockVersion); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	unchanged, err := updateCast(ctx, db, saved, bindOnly(saved, url.Values{"product[inventory_count]": {"0"}}, p.InventoryCount), saved.LockVersion)
	if err != nil || unchanged.LockVersion != 1 {
		t.Fatal(unchanged, err)
	}
}

func TestMatchingFormStaleRestock(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	original, err := Products.Create(ctx, db, Products.Name.Set("Tea"), Products.InventoryCount.Set(0))
	if err != nil {
		t.Fatal(err)
	}
	if err := Subscribe(ctx, db, original.ID, "tea@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, err := Products.Update(ctx, db, original.ID, original.LockVersion, Products.Name.Set("Green Tea")); err != nil {
		t.Fatal(err)
	}
	current, err := Products.Find(ctx, db, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Both a fresh controller read and a stale row paired with a newer
	// submitted version must reject the mismatched snapshot, even on no-op.
	for _, n := range []string{"0", "5"} {
		form := url.Values{"product[inventory_count]": {n}}
		if _, err := updateCast(ctx, db, current, bind(current, form), original.LockVersion); !errors.Is(err, record.ErrStale) {
			t.Fatalf("stale form: %v", err)
		}
		if _, err := updateCast(ctx, db, original, bind(original, form), current.LockVersion); !errors.Is(err, record.ErrStale) {
			t.Fatalf("stale model: %v", err)
		}
	}
	if worked, err := DeliverRestock(ctx, db); err != nil || worked {
		t.Fatal(worked, err)
	}
	input := bind(current, url.Values{"product[inventory_count]": {"5"}})
	saved, err := updateCast(ctx, db, current, input, current.LockVersion)
	if err != nil || saved.InventoryCount != 5 || saved.Name != "Green Tea" || saved.LockVersion != current.LockVersion+1 {
		t.Fatal(saved, err)
	}
	if _, err := updateCast(ctx, db, current, input, current.LockVersion); !errors.Is(err, record.ErrStale) {
		t.Fatalf("stale replay: %v", err)
	}
	for _, want := range []bool{true, false} {
		if worked, err := DeliverRestock(ctx, db); err != nil || worked != want {
			t.Fatal(worked, err)
		}
	}
}

func TestFormScopeAndPermissions(t *testing.T) {
	old := Product{ID: 7, Name: "Tea", InventoryCount: 2}
	form := url.Values{"product[name]": {"Coffee"}, "restock[inventory_count]": {"8"}, "inventory_count": {"999"}, "product[lock_version]": {"1"}}
	normal := bind(old, form)
	if normal.issues.Len() != 0 || len(normal.values) != 1 || normal.values[0].Name() != "name" {
		t.Fatal(normal)
	}
	var permitted []model.Attribute[Product]
	if empty := bindOnly(old, form, permitted...); len(empty.values) != 0 {
		t.Fatal("empty policy widened")
	}
	restock := cast(old, scopedParams(form, "restock"), Products.InventoryCount)
	if len(restock.values) != 1 || restock.values[0].Name() != "inventory_count" || restock.values[0].Value() != int32(8) {
		t.Fatal(restock)
	}
}

func TestMatchingFormRejectsInvalidWrites(t *testing.T) {
	p := Products
	params := scopedParams(url.Values{"product[name]": {"Tea"}, "product[inventory_count]": {"bad"}}, "product")
	for _, input := range []permittedParams[Product]{
		cast(Product{}, params, p.Name, p.InventoryCount),
		cast(Product{}, params, p.Name, p.Name),
		cast(Product{}, params, p.LockVersion),
		cast(Product{}, params, model.Field[Product, int32]("name")),
		bindOnly(Product{}, url.Values{"product[name]": {"A", "B"}}, p.Name),
	} {
		_, insertErr := insertCast(t.Context(), nil, input)
		_, updateErr := updateCast(t.Context(), nil, Product{}, input, 0)
		for _, err := range []error{insertErr, updateErr} {
			var issues model.Errors[Product]
			if !errors.As(err, &issues) || issues.Len() != 1 {
				t.Fatalf("expected validation failure, got %v", err)
			}
		}
	}
}

func BenchmarkMatchingForm(b *testing.B) {
	old := Product{ID: 7, Name: "Tea", InventoryCount: 2}
	form := url.Values{"product[name]": {"Coffee"}, "product[inventory_count]": {"0"}}
	b.Run("columns", func(b *testing.B) {
		for b.Loop() {
			input := bind(old, form)
			_ = editFields(input.values)(&old)
		}
	})
	b.Run("operation", func(b *testing.B) {
		for b.Loop() {
			e := editProduct(old, formPatch(form))
			_ = e.fields(&old)
		}
	})
}
