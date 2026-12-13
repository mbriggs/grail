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

type productPatch struct {
	name  supplied[string]
	count supplied[int32]
}

// A decoder can only supply these two fields. ID, expected version and
// authorization come from the caller outside this shape.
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
	input       ProductInput
	name, count presence
	issues      model.Errors[Product]
}

func assign[V any](issues *model.Errors[Product], field model.TypedField[Product, V], dst *V, in supplied[V]) {
	switch in.state {
	case absent:
		return
	case null:
		issues.AddCode(field, "null", "Cannot be null.")
	case present:
		*dst = in.value
	default:
		issues.AddCode(field, "cast", "Invalid value.")
	}
}

func editProduct(old Product, patch productPatch) productEdit {
	e := productEdit{
		id: old.ID, version: old.LockVersion,
		name: patch.name.state, count: patch.count.state,
		input: ProductInput{Name: old.Name, InventoryCount: old.InventoryCount},
	}
	assign(&e.issues, Products.Name, &e.input.Name, patch.name)
	assign(&e.issues, Products.InventoryCount, &e.input.InventoryCount, patch.count)
	if patch.name.state == present {
		e.input.Name = strings.TrimSpace(e.input.Name)
	}
	e.input.validateInto(&e.issues)
	return e
}

func (e productEdit) save(ctx context.Context, db record.Database) (Product, error) {
	if err := e.issues.Err(); err != nil {
		return Product{}, err
	}
	if e.id == 0 {
		return Product{}, errors.New("edit requires an existing product")
	}
	return saveProductEdit(ctx, db, e.id, &e.version, e.changes)
}

func (e productEdit) changes(old Product) record.Changes[Product] {
	var changes record.Changes[Product]
	if e.name == present {
		record.Set(&changes, Products.Name, old.Name, e.input.Name)
	}
	if e.count == present {
		record.Set(&changes, Products.InventoryCount, old.InventoryCount, e.input.InventoryCount)
	}
	return changes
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
				if edit.input.Name != name.effective || edit.input.InventoryCount != count.effective {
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
				changes := edit.changes(old)
				if !slices.Equal(changes.Diff().Names(), changed) {
					t.Fatal(changes.Diff().Names(), changed)
				}
			})
		}
	}
}

func TestProductEditCommit(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	p := Products
	old, err := CreateProduct(ctx, db, p.Name.Set(" Tea "), p.InventoryCount.Set(0))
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
