package model_test

import (
	"math"
	"regexp"
	"testing"

	"github.com/mbriggs/grail/model"
)

type color string

func TestRules(t *testing.T) {
	const name = model.Field[item, string]("name")
	const count = model.Field[item, int32]("inventory_count")
	hex := regexp.MustCompile(`\A[0-9a-f]{6}\z`)
	colors := []color{"red", "blue"}
	type errs = model.Errors[item]
	for what, test := range map[string]struct {
		code string
		add  func(*errs)
	}{
		"at the limit":        {"", func(e *errs) { e.MaxLength(name, "żółć", 4, "") }},
		"over the limit":      {"too_long", func(e *errs) { e.MaxLength(name, "żółć!", 4, "") }},
		"separate accent":     {"too_long", func(e *errs) { e.MaxLength(name, "e\u0301", 1, "") }},
		"long blank":          {"too_long", func(e *errs) { e.MaxLength(name, "     ", 4, "") }},
		"long enough":         {"", func(e *errs) { e.MinLength(name, "żółć", 4, "") }},
		"too short":           {"too_short", func(e *errs) { e.MinLength(name, "żół", 4, "") }},
		"empty is too short":  {"too_short", func(e *errs) { e.MinLength(name, "", 4, "") }},
		"match":               {"", func(e *errs) { e.Match(name, "1a2b3c", hex, "") }},
		"line after a match":  {"invalid", func(e *errs) { e.Match(name, "1a2b3c\n", hex, "") }},
		"empty doesn't match": {"invalid", func(e *errs) { e.Match(name, "", hex, "") }},
		"allowed":             {"", func(e *errs) { e.OneOf(name, color("red"), colors, "") }},
		"not allowed":         {"not_allowed", func(e *errs) { e.OneOf(name, color("green"), colors, "") }},
		"empty isn't allowed": {"not_allowed", func(e *errs) { e.OneOf(name, color(""), colors, "") }},
		"zero isn't allowed":  {"not_allowed", func(e *errs) { e.OneOf(count, 0, []int{1, 2}, "") }},
		"nothing is allowed":  {"not_allowed", func(e *errs) { e.OneOf(count, 1, nil, "") }},
		"lowest":              {"", func(e *errs) { e.Between(count, 1, 1, 3, "") }},
		"highest":             {"", func(e *errs) { e.Between(count, 3, 1, 3, "") }},
		"below":               {"out_of_range", func(e *errs) { e.Between(count, 0, 1, 3, "") }},
		"above":               {"out_of_range", func(e *errs) { e.Between(count, 4, 1, 3, "") }},
		"not a number":        {"out_of_range", func(e *errs) { e.Between(count, math.NaN(), 0, 1, "") }},
		"invalid bytes":       {"", func(e *errs) { e.MaxLength(name, "a\xff\ufffd", 3, "") }},
	} {
		t.Run(what, func(t *testing.T) {
			var e errs
			test.add(&e)
			var codes []string
			for issue := range e.All() {
				codes = append(codes, issue.Code)
			}
			if test.code == "" && len(codes) != 0 || test.code != "" && (len(codes) != 1 || codes[0] != test.code) {
				t.Errorf("got %q, want %q", codes, test.code)
			}
		})
	}
}

// One mistake gives one message, and another field still gets its own.
func TestRulesAfterAnIssue(t *testing.T) {
	const name = model.Field[item, string]("name")
	const count = model.Field[item, int32]("inventory_count")
	var e model.Errors[item]
	e.Require(name, " ", "Enter a name.")
	e.MinLength(name, " ", 3, "Use at least 3 characters.")
	e.Between(count, 0, 1, 9, "Choose 1 to 9.")
	if e.Len() != 2 || e.Message(name) != "Enter a name." || !e.HasCode(count, "out_of_range") {
		t.Errorf("got %v", e)
	}
}

func TestRulesKeepTheFirstIssue(t *testing.T) {
	const name = model.Field[item, string]("name")
	var e model.Errors[item]
	e.AddCode(name, "taken", "This name is taken.")
	e.MaxLength(name, "Ada", 2, "Use at most 2 characters.")
	if e.Len() != 1 || !e.HasCode(name, "taken") {
		t.Errorf("got %v", e)
	}
	e.Check(name, false, "reserved", "This name is reserved.")
	if e.Len() != 1 {
		t.Error("Check should leave a field that already has an issue")
	}
	e.Require(name, "", "Enter a name.")
	if e.Len() != 2 {
		t.Error("Require should always add its own issue")
	}
}

func TestRequireValue(t *testing.T) {
	const shelf = model.Field[item, int32]("shelf_id")
	var e model.Errors[item]
	e.RequireValue(shelf, new(int32), "Choose a shelf.")
	if e.Len() != 0 {
		t.Error("zero is a value")
	}
	e.RequireValue(shelf, nil, "Choose a shelf.")
	if e.Len() != 1 || !e.HasCode(shelf, "blank") {
		t.Errorf("got %v", e)
	}
}

func TestCheck(t *testing.T) {
	const name = model.Field[item, string]("name")
	var e model.Errors[item]
	e.Check(name, true, "taken", "This name is taken.")
	if e.Len() != 0 {
		t.Error("Check added an issue to a value that passed")
	}
	e.Check(name, false, "taken", "This name is taken.")
	if e.Len() != 1 || !e.HasCode(name, "taken") {
		t.Errorf("got %v", e)
	}
}

func TestEmptyValues(t *testing.T) {
	text, zero := "Ada", ""
	if model.Value(&text) != "Ada" || model.Value[string](nil) != "" || model.Value(&zero) != "" {
		t.Error("Value should read a pointer, or give the zero value for nil")
	}
	if p := model.Optional(color("red")); p == nil || *p != "red" {
		t.Errorf("Optional gave %v", p)
	}
	if model.Optional("") != nil || model.Optional(" ") == nil {
		t.Error("only an empty text is nil")
	}
}
