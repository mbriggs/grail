package model_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/model"
)

type item struct{}

func TestNilFieldsAddBaseIssues(t *testing.T) {
	var errs model.Errors[item]
	errs.Add(nil, "invalid item")
	errs.AddCode(nil, "closed", "closed item")
	errs.Require(nil, " ", "missing value")
	errs.Require(nil, "present", "unexpected")
	var want model.Errors[item]
	want.AddBase("invalid", "invalid item")
	want.AddBase("closed", "closed item")
	want.AddBase("blank", "missing value")
	if !slices.Equal(slices.Collect(errs.All()), slices.Collect(want.All())) || !errs.HasCode(nil, "closed") || errs.Message(nil) != "invalid item" {
		t.Fatal(errs)
	}
}

func TestErrors(t *testing.T) {
	stock := model.Field[item, int32]("stock")
	name := model.Field[item, string]("name")
	var errs model.Errors[item]
	errs.Require(name, "  ", "missing name")
	errs.Add(name, "secondary")
	if errs.Message(name) != "missing name" || errs.Message(stock) != "" {
		t.Fatal(errs)
	}
}

func TestValidationResult(t *testing.T) {
	var e model.Errors[item]
	if e.Err() != nil {
		t.Fatal("empty validation must return nil")
	}
	name := model.Field[item, string]("name")
	e.Require(name, " ", "required")
	e.AddCode(name, "taken", "already taken")
	e.AddBase("closed", "orders closed")
	var invalid model.Errors[item]
	if !errors.As(fmt.Errorf("save: %w", e.Err()), &invalid) || invalid.Len() != 3 || invalid.Error() != "name: required, name: already taken, orders closed" {
		t.Fatal(invalid)
	}
	issues := slices.Collect(invalid.All())
	if issues[0].Code != "blank" || issues[1].Code != "taken" || issues[2].Field != "" || issues[2].Code != "closed" {
		t.Fatal(issues)
	}
}

func TestIssueBranches(t *testing.T) {
	field := model.Field[item, string]("name")
	var root model.Errors[item]
	for n := range 65 {
		original := slices.Collect(root.All())
		left, right := root, root
		left.AddCode(field, "left", "left")
		frozen := left.Err()
		right.AddBase("right", "right")
		left.AddBase("later", "later")
		var saved model.Errors[item]
		if !errors.As(frozen, &saved) {
			t.Fatal("lost validation error")
		}
		check := func(label string, branch model.Errors[item], more ...model.Issue) {
			t.Helper()
			want := slices.Concat(original, more)
			if got := slices.Collect(branch.All()); !slices.Equal(got, want) || branch.Len() != len(want) {
				t.Fatalf("%d %s: got %v, want %v", n, label, got, want)
			}
		}
		first := model.Issue{Field: "name", Code: "left", Message: "left"}
		check("root", root)
		check("left", left, first, model.Issue{Code: "later", Message: "later"})
		check("right", right, model.Issue{Code: "right", Message: "right"})
		check("saved", saved, first)
		root.Add(field, fmt.Sprint(n))
	}
}

func BenchmarkValidationIssues(b *testing.B) {
	field := model.Field[item, string]("name")
	for _, n := range []int{0, 1, 4, 32, 256} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var issues model.Errors[item]
				for range n {
					issues.Add(field, "invalid")
				}
				if n == 0 {
					if issues.Err() != nil {
						b.Fatal("unexpected error")
					}
					continue
				}
				if issues.Message(field) != "invalid" {
					b.Fatal("missing message")
				}
				for issue := range issues.All() {
					if issue.Field != "name" {
						b.Fatal(issue)
					}
				}
			}
		})
	}
}

func TestConcurrentIssueBranches(t *testing.T) {
	var base model.Errors[item]
	for range 3 {
		base.AddBase("shared", "common")
	}
	before := base.Err()
	for i := range 16 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			branch := base
			branch.AddBase("operation", t.Name())
			if errtree.Exact(before, branch.Err()) || !errtree.Exact(before, base.Err()) {
				t.Fatal("lost snapshot identity")
			}
			var count int
			for issue := range branch.All() {
				count++
				if count == 4 && issue.Message != t.Name() {
					t.Fatal(issue)
				}
			}
			if count != 4 || base.Len() != 3 {
				t.Fatal(count, base)
			}
			for issue := range branch.All() {
				if issue.Code != "shared" {
					t.Fatal(issue)
				}
				break
			}
		})
	}
}

func TestErrorMessages(t *testing.T) {
	var e model.Errors[item]
	name := model.Field[item, string]("name")
	check := func(want string) {
		t.Helper()
		if data, err := json.Marshal(e); err != nil || string(data) != want {
			t.Fatalf("got %s, %v want %s", data, err, want)
		}
	}
	check("{}")
	if e.Has(nil) || e.Has(name) || e.HasCode(name, "") {
		t.Fatal("empty result matched")
	}
	e.AddCode(name, "", "")
	if !e.Has(name) || !e.HasCode(name, "") || e.HasCode(name, "invalid") || e.Has(nil) {
		t.Fatal("empty code or message")
	}
	e.AddBase("closed", "Unavailable")
	e.AddCode(name, "taken", "Already taken")
	e.Add(name, "Already taken")
	e.Add(model.Field[item, string]("base"), "Field error")
	if !e.Has(nil) || !e.HasCode(nil, "closed") || e.HasCode(nil, "invalid") || e.HasCode(name, "closed") || !e.HasCode(name, "taken") {
		t.Fatal(e)
	}
	check(`{"base":["Unavailable","Field error"],"name":["","Already taken","Already taken"]}`)
}

func TestImportIssues(t *testing.T) {
	var child model.Errors[struct{}]
	child.AddCode(model.Field[struct{}, string]("code"), "invalid", "Check code.")
	child.AddBase("closed", "Closed.")
	original := slices.Collect(child.All())
	var parent model.Errors[item]
	parent.Import("packs[1].barcodes[0]", original...)
	parent.Import("", original...)
	want := []model.Issue{
		{Field: "packs[1].barcodes[0].code", Code: "invalid", Message: "Check code."},
		{Field: "packs[1].barcodes[0].base", Code: "closed", Message: "Closed."},
	}
	if got := slices.Collect(parent.All()); !slices.Equal(got, slices.Concat(want, slices.Collect(child.All()))) {
		t.Fatal(got)
	}
}

func TestBaseMessage(t *testing.T) {
	var errs model.Errors[item]
	errs.Add(model.Field[item, string]("name"), "missing name")
	if errs.Message(nil) != "" {
		t.Fatal(errs)
	}
	errs.AddBase("invalid", "invalid order")
	errs.AddBase("closed", "already closed")
	if got := errs.Message(nil); got != "invalid order" {
		t.Fatal(got)
	}
}
