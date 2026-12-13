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
	read    func(string) []string
	display func(name, kind, value string)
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
	castFormField(*rowCast[T], model.Attribute[T], formParams)
	formScope() string
}

func bind[T interface {
	formRow[T]
	formFields() []model.Attribute[T]
}](row T, form url.Values) rowCast[T] {
	return bindOnly(row, form, row.formFields()...)
}

// An empty explicit policy must stay empty, even on a row with defaults.
func bindOnly[T formRow[T]](row T, form url.Values, fields ...model.Attribute[T]) rowCast[T] {
	return cast(row, scopedParams(form, row.formScope()), fields...)
}

type rowCast[T any] struct {
	original T
	fields   []model.Attribute[T]
	messages map[string]string
	insert   []record.Assignment[T]
	update   record.Changes[T]
	issues   model.Errors[T]
}

func cast[T interface {
	castFormField(*rowCast[T], model.Attribute[T], formParams)
}](old T, params formParams, fields ...model.Attribute[T]) rowCast[T] {
	cs := rowCast[T]{original: old, fields: slices.Clone(fields)}
	seen := make(map[string]bool, len(fields))
	for _, field := range fields {
		name := field.FieldName(nil)
		if seen[name] {
			cs.issues.AddCode(field, "duplicate", "Field permitted twice.")
			continue
		}
		seen[name] = true
		old.castFormField(&cs, field, params)
	}
	return cs
}

type formColumn[T, V any] interface {
	model.TypedField[T, V]
	record.Writable[T, V]
}

func castValue[T, V any](cs *rowCast[T], col formColumn[T, V], before V, params formParams, kind string, parse func(string) (V, error), format func(V) string) {
	name := col.FieldName(nil)
	raw := params.read(name)
	if params.display != nil {
		value := format(before)
		if len(raw) > 0 {
			value = raw[0]
		}
		params.display(name, kind, value)
	}
	input := formField(raw, parse)
	value := checkField(&cs.issues, col, before, input)
	if value.state != present {
		return
	}
	cs.insert = append(cs.insert, col.Set(value.value))
	record.Set(&cs.update, col, before, value.value)
}

func parseName(s string) (string, error) { return s, nil }
func parseStock(s string) (int32, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	return int32(n), err
}

// Stand-in for the generated part. Exact column matching rejects forged
// field types with the same SQL name and fields without an input codec.
func (p Product) castFormField(cs *rowCast[Product], field model.Attribute[Product], params formParams) {
	switch field {
	case Products.Name:
		castValue(cs, Products.Name, p.Name, params, "text", parseName, func(s string) string { return s })
	case Products.InventoryCount:
		castValue(cs, Products.InventoryCount, p.InventoryCount, params, "integer", parseStock, func(n int32) string { return strconv.FormatInt(int64(n), 10) })
	default:
		cs.issues.AddCode(field, "unsupported", "Field cannot be submitted.")
	}
}

func insertCast(ctx context.Context, db record.DB, cs rowCast[Product]) (Product, error) {
	if err := cs.issues.Err(); err != nil {
		return Product{}, err
	}
	return CreateProduct(ctx, db, cs.insert...)
}

// expected is the version the browser saw, independent of the row loaded
// by the controller. Never let the submitted version become an assignment.
func updateCast(ctx context.Context, db record.Database, cs rowCast[Product], expected int64) (Product, error) {
	if err := cs.issues.Err(); err != nil {
		return Product{}, err
	}
	if cs.original.LockVersion != expected {
		return Product{}, record.ErrStale
	}
	return saveProductEdit(ctx, db, cs.original.ID, &expected, func(Product) record.Changes[Product] { return cs.update })
}

func TestMatchingForm(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	if _, err := db.Exec(ctx, "ALTER TABLE products ALTER COLUMN inventory_count SET DEFAULT 7"); err != nil {
		t.Fatal(err)
	}
	p := Products
	form := url.Values{"product[name]": {"Tea"}, "product[id]": {"999"}, "product[lock_version]": {"999"}}
	cs := bind(Product{}, form)
	tea, err := insertCast(ctx, db, cs)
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
	saved, err := updateCast(ctx, db, edit, tea.LockVersion)
	if err != nil || saved.ID != tea.ID || saved.Name != "Tea" || saved.InventoryCount != 0 || saved.LockVersion != 1 || tea.InventoryCount != 7 {
		t.Fatal(saved, err)
	}
	if _, err := updateCast(ctx, db, edit, tea.LockVersion); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	unchanged, err := updateCast(ctx, db, bindOnly(saved, url.Values{"product[inventory_count]": {"0"}}, p.InventoryCount), saved.LockVersion)
	if err != nil || unchanged.LockVersion != 1 {
		t.Fatal(unchanged, err)
	}
}

func TestMatchingFormStaleRestock(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	original, err := CreateProduct(ctx, db, Products.Name.Set("Tea"), Products.InventoryCount.Set(0))
	if err != nil {
		t.Fatal(err)
	}
	if err := Subscribe(ctx, db, original.ID, "tea@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateProduct(ctx, db, original.ID, original.LockVersion, Products.Name.Set("Green Tea")); err != nil {
		t.Fatal(err)
	}
	current, err := FindProduct(ctx, db, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Both a fresh controller read and a stale row paired with a newer
	// submitted version must reject the mismatched snapshot, even on no-op.
	for _, n := range []string{"0", "5"} {
		form := url.Values{"product[inventory_count]": {n}}
		if _, err := updateCast(ctx, db, bind(current, form), original.LockVersion); !errors.Is(err, record.ErrStale) {
			t.Fatalf("stale form: %v", err)
		}
		if _, err := updateCast(ctx, db, bind(original, form), current.LockVersion); !errors.Is(err, record.ErrStale) {
			t.Fatalf("stale model: %v", err)
		}
	}
	if worked, err := DeliverRestock(ctx, db); err != nil || worked {
		t.Fatal(worked, err)
	}
	cs := bind(current, url.Values{"product[inventory_count]": {"5"}})
	saved, err := updateCast(ctx, db, cs, current.LockVersion)
	if err != nil || saved.InventoryCount != 5 || saved.Name != "Green Tea" || saved.LockVersion != current.LockVersion+1 {
		t.Fatal(saved, err)
	}
	if _, err := updateCast(ctx, db, cs, current.LockVersion); !errors.Is(err, record.ErrStale) {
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
	if normal.issues.Len() != 0 || !normal.update.Changed(Products.Name) || normal.update.Changed(Products.InventoryCount) || len(normal.insert) != 1 {
		t.Fatal(normal)
	}
	var permitted []model.Attribute[Product]
	if empty := bindOnly(old, form, permitted...); empty.update.Any() || len(empty.insert) != 0 {
		t.Fatal("empty policy widened")
	}
	restock := cast(old, scopedParams(form, "restock"), Products.InventoryCount)
	delta := record.ChangeFor(restock.update.Diff(), Products.InventoryCount)
	if delta.After != 8 || delta.Before != 2 || restock.update.Changed(Products.Name) {
		t.Fatal(restock)
	}
}

func TestMatchingFormRejectsInvalidWrites(t *testing.T) {
	p := Products
	params := scopedParams(url.Values{"product[name]": {"Tea"}, "product[inventory_count]": {"bad"}}, "product")
	for _, cs := range []rowCast[Product]{
		cast(Product{}, params, p.Name, p.InventoryCount),
		cast(Product{}, params, p.Name, p.Name),
		cast(Product{}, params, p.LockVersion),
		cast(Product{}, params, model.Field[Product, int32]("name")),
		bindOnly(Product{}, url.Values{"product[name]": {"A", "B"}}, p.Name),
	} {
		_, insertErr := insertCast(t.Context(), nil, cs)
		_, updateErr := updateCast(t.Context(), nil, cs, 0)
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
			cs := bind(old, form)
			_ = cs.update.Assignments()
		}
	})
	b.Run("operation", func(b *testing.B) {
		for b.Loop() {
			e := editProduct(old, formPatch(form))
			_ = e.changes(old).Assignments()
		}
	})
}
