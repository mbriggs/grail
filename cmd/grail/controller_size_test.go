package main

import (
	"bytes"
	"testing"
)

func scaffoldModes() []struct{ sqlite, compact bool } {
	return []struct{ sqlite, compact bool }{{}, {sqlite: true}, {compact: true}, {sqlite: true, compact: true}}
}

func TestControllerSize(t *testing.T) {
	cfg := packages{
		Records: []recordPackage{
			{Package: "domain", Output: "domain/records.gen.go"},
			{Package: "inventory", Output: "inventory/records.gen.go"},
			{Package: "identity", Output: "identity/records.gen.go"},
			{Package: "chat", Output: "chat/records.gen.go"},
		},
		owners: map[string]int{"": 0, "products": 1, "people": 2, "rooms": 3},
	}
	for _, mode := range scaffoldModes() {
		sqlite, compact := mode.sqlite, mode.compact
		for _, fields := range [][]string{
			{"name:string", "inventory_count:integer"},
			{"total:decimal:uniq", "external_id:uuid:uniq", "lock_version:integer"},
			{"starts_at:datetime", "expires_at:timestamp", "lock_version:integer"},
			{"sku:string:uniq", "quantity:bigint:index", "rate:float", "lock_version:integer"},
			{"name:string", "inventory_count:integer", "lock_version:integer"},
			{"product:references", "body:text"},
			{"product:references", "body:text", "lock_version:integer"},
			{"order:references", "body:text", "lock_version:integer"},
			{"product:belongs_to", "person:references", "lock_version:integer"},
			{"product:references", "person:references", "room:references", "lock_version:integer"},
			{"order:references", "product:references:uniq", "room:references", "person:belongs_to",
				"company:references", "supplier:references", "country:references", "warehouse:references",
				"address:references", "route:references", "shelf:references", "parcel:references", "lock_version:integer"},
			{"active:boolean", "email:string", "delivery_on:date", "bio:text", "lock_version:integer"},
		} {
			r := resource{SQLite: sqlite, Compact: compact, Module: "example.org/shop", Package: "domain", Domain: "domain", Scope: "item", Table: "items", Model: "Item", Controller: "Items", Relation: "Items"}
			if err := r.bindFields(fields, cfg); err != nil {
				t.Fatal(err)
			}
			src, err := r.render("controller")
			if err != nil {
				t.Fatal(err)
			}
			lines := bytes.Count(src, []byte("\n"))
			t.Logf("sqlite=%v compact=%v %v: %d lines", sqlite, compact, fields, lines)
			if lines >= 75 {
				t.Errorf("expected fewer than 75 controller lines, got %d\n%s", lines, src)
			}
			if len(r.References) != 0 {
				checkReferenceInput(t, r, src)
			}
		}
	}
}

func checkReferenceInput(t *testing.T, r resource, controller []byte) {
	t.Helper()
	input, err := r.render("model")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(controller, []byte("model.References")) || !bytes.Contains(controller, []byte("in.Save(ctx, c.DB,")) {
		t.Fatalf("parent checks leaked into the controller:\n%s", controller)
	}
	if !bytes.Contains(input, []byte("refs.Validate(ctx, tx)")) || bytes.Count(input, []byte("does not exist.")) != len(r.References) {
		t.Fatalf("missing parent checks in the write transaction:\n%s", input)
	}
	locks := 0
	if !r.SQLite {
		locks = len(r.References)
	}
	if got := bytes.Count(input, []byte("ForKeyShare()")); got != locks {
		t.Fatalf("got %d parent locks, want %d\n%s", got, locks, input)
	}
}

// An additional scalar column needs a migration, the domain input and
// the detail view. In particular the request test must follow the form.
func TestScaffoldColumnEdits(t *testing.T) {
	cfg := packages{Records: []recordPackage{{Package: "domain", Output: "domain/records.gen.go"}}, owners: map[string]int{"": 0}}
	for _, mode := range scaffoldModes() {
		sqlite, compact := mode.sqlite, mode.compact
		render := func(name string, fields ...string) []byte {
			t.Helper()
			r := resource{SQLite: sqlite, Compact: compact, Module: "example.org/shop", Package: "domain", Domain: "domain", Scope: "item", Table: "items", Model: "Item", Controller: "Items", Relation: "Items"}
			if err := r.bindFields(fields, cfg); err != nil {
				t.Fatal(err)
			}
			src, err := r.render(name)
			if err != nil {
				t.Fatal(err)
			}
			return src
		}
		for _, name := range []string{"model", "controller", "test", "index.html", "new.html", "edit.html", "show.html", "fields.html", "routes"} {
			before := render(name, "name:string", "lock_version:integer")
			after := render(name, "name:string", "lock_version:integer", "stock:integer", "total:decimal", "external_id:uuid")
			if sqlite && (name == "model" || name == "controller") &&
				(bytes.Contains(after, []byte("record/core")) || !bytes.Contains(after, []byte("sqlite.ErrStale"))) {
				t.Fatalf("%s should use the SQLite adapter for stale writes", name)
			}
			changed := !bytes.Equal(before, after)
			if changed != (name == "model" || name == "show.html") {
				t.Errorf("sqlite=%v compact=%v: %s changed=%v", sqlite, compact, name, changed)
			}
		}
	}
}
