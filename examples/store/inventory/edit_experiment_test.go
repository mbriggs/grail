package inventory

import (
	"bytes"
	"context"
	"encoding/json"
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

// D2 experiment. Keep the proposed application contract private until we
// have compared it with a registration spanning more than one table.
type presence uint8

const (
	absent presence = iota
	null
	malformed
	present
)

type supplied[V any] struct {
	state presence
	value V
}

func provide[V any](v V) supplied[V] { return supplied[V]{present, v} }

// ID, expected version and authorization come from the caller.
type productPatch struct {
	name  supplied[string]
	count supplied[int32]
}

func jsonField[V any](raw json.RawMessage) supplied[V] {
	if raw == nil {
		return supplied[V]{}
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return supplied[V]{state: null}
	}
	var v V
	if json.Unmarshal(raw, &v) != nil {
		return supplied[V]{state: malformed}
	}
	return provide(v)
}

func formField[V any](values []string, parse func(string) (V, error)) supplied[V] {
	if len(values) == 0 {
		return supplied[V]{}
	}
	if len(values) != 1 {
		return supplied[V]{state: malformed}
	}
	v, err := parse(values[0])
	if err != nil {
		return supplied[V]{state: malformed}
	}
	return provide(v)
}

func formPatch(values url.Values) productPatch {
	return productPatch{
		name: formField(values["product[name]"], func(s string) (string, error) { return s, nil }),
		count: formField(values["product[inventory_count]"], func(s string) (int32, error) {
			n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
			return int32(n), err
		}),
	}
}

type productEdit struct {
	id, version int64
	input       productPatch
	issues      model.Errors[Product]
}

// Only transform submitted values. Omitted values still participate in
// invariants on the resulting product.
func (in supplied[V]) normalize(f func(V) V) supplied[V] {
	if in.state == present {
		in.value = f(in.value)
	}
	return in
}

func checkField[T, V any](issues *model.Errors[T], field model.TypedField[T, V], old V, in supplied[V], rules ...func(*model.Errors[T], V)) supplied[V] {
	if in.state != present {
		in.value = old
	}
	switch in.state {
	case null:
		issues.AddCode(field, "null", "Cannot be null.")
	case malformed:
		issues.AddCode(field, "cast", "Invalid value.")
	default:
		for _, validate := range rules {
			validate(issues, in.value)
		}
	}
	return in
}

func editProduct(old Product, patch productPatch) productEdit {
	var issues model.Errors[Product]
	patch.name = checkField(&issues, Products.Name, old.Name, patch.name.normalize(strings.TrimSpace), validateName)
	patch.count = checkField(&issues, Products.InventoryCount, old.InventoryCount, patch.count, validateStock)
	return productEdit{id: old.ID, version: old.LockVersion, input: patch, issues: issues}
}

func (e productEdit) save(ctx context.Context, db record.DB) (Product, error) {
	if err := e.issues.Err(); err != nil {
		return Product{}, err
	}
	if e.id == 0 {
		return Product{}, errors.New("edit requires an existing product")
	}
	return saveProductEdit(ctx, db, e.id, &e.version, func(old Product) Product {
		if e.input.name.state == present {
			old.Name = e.input.name.value
		}
		if e.input.count.state == present {
			old.InventoryCount = e.input.count.value
		}
		return old
	})
}

func (e productEdit) fields(old *Product) record.Row[Product] {
	if e.issues.Len() != 0 {
		return nil
	}
	var fields record.Row[Product]
	if name := e.input.name; name.state == present && name.value != old.Name {
		fields = append(fields, Products.Name.Set(name.value))
	}
	if count := e.input.count; count.state == present && count.value != old.InventoryCount {
		fields = append(fields, Products.InventoryCount.Set(count.value))
	}
	return fields
}

func TestProductEditInputHistories(t *testing.T) {
	ctx := t.Context()
	old := Product{ID: 7, Name: "Tea", InventoryCount: 2, LockVersion: 0}
	for _, name := range []struct{ raw, effective, code string }{
		{"", "Tea", ""}, {"null", "Tea", "null"}, {"42", "Tea", "cast"}, {`"  "`, "", "blank"}, {`" Tea "`, "Tea", ""}, {`" Coffee "`, "Coffee", ""},
	} {
		for _, count := range []struct {
			raw       string
			effective int32
			code      string
		}{
			{"", 2, ""}, {"null", 2, "null"}, {`"bad"`, 2, "cast"}, {"2147483648", 2, "cast"}, {"0", 0, ""}, {"2", 2, ""}, {"4", 4, ""}, {"-1", -1, "invalid"},
		} {
			t.Run("name="+name.raw+"/count="+count.raw, func(t *testing.T) {
				patch := productPatch{}
				if name.raw != "" {
					patch.name = jsonField[string]([]byte(name.raw))
				}
				if count.raw != "" {
					patch.count = jsonField[int32]([]byte(count.raw))
				}
				edit := editProduct(old, patch)
				if edit.input.name.value != name.effective || edit.input.count.value != count.effective {
					t.Fatal(edit)
				}
				want := map[string]string{"name": name.code, "inventory_count": count.code}
				var got []string
				for issue := range edit.issues.All() {
					if want[issue.Field] != issue.Code || issue.Code == "" {
						t.Fatal(issue)
					}
					got = append(got, issue.Field)
					delete(want, issue.Field)
				}
				for _, code := range want {
					if code != "" {
						t.Fatal("missing issue", code)
					}
				}
				if len(got) > 0 {
					if len(edit.fields(&old)) != 0 {
						t.Fatal("invalid edit exposed partial assignments")
					}
					if _, err := edit.save(ctx, nil); err == nil {
						t.Fatal("invalid edit accepted")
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
				var names []string
				for _, f := range edit.fields(&old) {
					names = append(names, f.Name())
				}
				if !slices.Equal(names, changed) {
					t.Fatal(names, changed)
				}
			})
		}
	}
}

func TestProductEditCommit(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	p := Products
	old, err := Products.Create(ctx, db, p.Name.Set(" Tea "), p.InventoryCount.Set(0))
	if err != nil {
		t.Fatal(err)
	}
	if err := Subscribe(ctx, db, old.ID, "tea@example.org"); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"product[inventory_count]": {"4"}, "product[id]": {"999"}, "product[lock_version]": {"999"}}
	html := editProduct(old, formPatch(form))
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"inventory_count":4,"lock_version":99,"id":999}`), &fields); err != nil {
		t.Fatal(err)
	}
	api := editProduct(old, productPatch{name: jsonField[string](fields["name"]), count: jsonField[int32](fields["inventory_count"])})
	trusted := editProduct(old, productPatch{count: provide(int32(4))})
	if html.input != api.input || html.input != trusted.input {
		t.Fatal(html, api, trusted)
	}
	form["product[inventory_count]"][0] = "bad"
	bad := editProduct(old, formPatch(form))
	if _, err := bad.save(ctx, nil); err == nil {
		t.Fatal("cast failure became zero")
	}
	form["product[inventory_count]"] = []string{"4", "0"}
	if _, err := editProduct(old, formPatch(form)).save(ctx, nil); err == nil {
		t.Fatal("ambiguous scalar")
	}
	saved, err := html.save(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID != old.ID || saved.Name != " Tea " || saved.InventoryCount != 4 || saved.LockVersion != 1 || old.InventoryCount != 0 {
		t.Fatal(saved, old)
	}
	for _, edit := range []productEdit{api, trusted, editProduct(old, productPatch{})} {
		if _, err := edit.save(ctx, db); !errors.Is(err, record.ErrStale) {
			t.Fatal(err)
		}
	}
	unchanged, err := editProduct(saved, productPatch{}).save(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.LockVersion != 1 {
		t.Fatal(unchanged)
	}
	for _, want := range []bool{true, false} {
		delivered, err := DeliverRestock(ctx, db)
		if err != nil || delivered != want {
			t.Fatal(delivered, err)
		}
	}
}

func BenchmarkProductEdit(b *testing.B) {
	old := Product{ID: 7, Name: "Tea", InventoryCount: 2}
	for _, tc := range []struct {
		name  string
		patch productPatch
	}{
		{"missing", productPatch{}},
		{"partial", productPatch{count: provide(int32(4))}},
		{"both", productPatch{name: provide(" Coffee "), count: provide(int32(0))}},
		{"invalid", productPatch{name: provide(" "), count: supplied[int32]{state: malformed}}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				e := editProduct(old, tc.patch)
				if e.issues.Len() == 0 {
					_ = e.fields(&old)
				}
			}
		})
	}
}

func TestProductEditRebase(t *testing.T) {
	// The checked patch can be previewed before the transaction. At write
	// time assignments must be relative to the actual locked row.
	old := Product{ID: 7, Name: " Tea ", InventoryCount: 2}
	same := editProduct(old, productPatch{count: provide(int32(2))})
	omitted := editProduct(old, productPatch{})
	locked := old
	locked.Name = "Coffee"
	locked.InventoryCount = 4
	if len(same.fields(&old)) != 0 || len(omitted.fields(&locked)) != 0 {
		t.Fatal("unexpected assignment")
	}
	fields := same.fields(&locked)
	if len(fields) != 1 || fields[0].Name() != "inventory_count" || fields[0].Value() != int32(2) {
		t.Fatal(fields)
	}
	if same.input.name.value != " Tea " || same.input.count.value != 2 {
		t.Fatal("preview mutated")
	}
}

func TestProductEditIssueOrder(t *testing.T) {
	old := Product{ID: 7, Name: "Tea", InventoryCount: 2}
	edit := editProduct(old, productPatch{name: provide("  "), count: supplied[int32]{state: malformed}})
	got := slices.Collect(edit.issues.All())
	if len(got) != 2 || got[0].Field != "name" || got[0].Code != "blank" || got[1].Field != "inventory_count" || got[1].Code != "cast" {
		t.Fatalf("issues in field order: %+v", got)
	}
}

// Expect checks submission independently of the effective value that
// validateName passes to Require. Preserve cast and null diagnostics.
func expect(edit productEdit, field model.Attribute[Product]) productEdit {
	var state presence
	switch field {
	case Products.Name:
		state = edit.input.name.state
	case Products.InventoryCount:
		state = edit.input.count.state
	}
	if state == absent && edit.issues.Message(field) == "" {
		edit.issues.AddCode(field, "missing", "Submit this field.")
	}
	return edit
}

func TestProductRequireAndExpect(t *testing.T) {
	old := Product{ID: 1, Name: "Tea", InventoryCount: 0}
	for _, tc := range []struct{ raw, required, expected string }{
		{"", "", "missing"}, {`" "`, "blank", "blank"}, {`"Tea"`, "", ""}, {"null", "null", "null"}, {"42", "cast", "cast"},
	} {
		var raw json.RawMessage
		if tc.raw != "" {
			raw = []byte(tc.raw)
		}
		base := editProduct(old, productPatch{name: jsonField[string](raw)})
		check := func(edit productEdit, want string) {
			t.Helper()
			if want == "" {
				if edit.issues.Len() != 0 {
					t.Fatal(tc.raw, edit.issues)
				}
				return
			}
			if edit.issues.Len() != 1 {
				t.Fatal(tc.raw, edit.issues)
			}
			for issue := range edit.issues.All() {
				if issue.Code != want || issue.Field != "name" {
					t.Fatal(tc.raw, want, issue)
				}
			}
			if _, err := edit.save(t.Context(), nil); err == nil {
				t.Fatal("invalid edit reached persistence")
			}
		}
		check(expect(base, Products.Name), tc.expected)
		check(base, tc.required)
	}
	zero := expect(editProduct(old, productPatch{count: provide(int32(0))}), Products.InventoryCount)
	if zero.issues.Len() != 0 || len(zero.fields(&old)) != 0 {
		t.Fatal("unchanged zero was supplied")
	}
	omitted := expect(editProduct(old, productPatch{}), Products.InventoryCount)
	if omitted.issues.Len() != 1 || omitted.issues.Message(Products.InventoryCount) == "" {
		t.Fatal("missing stock")
	}
}
