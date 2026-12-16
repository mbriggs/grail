package model_test

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"reflect"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/model"
)

func TestRailsErrors(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	name := model.Field[item, string]("name")
	count := model.Field[item, int32]("inventory_count")
	fields := []model.Attribute[item]{name, count, nil}
	input := [][3]string{
		{"name", "blank", "Enter a product name."},
		{"inventory_count", "invalid", "Stock cannot be negative."},
		{"base", "closed", "Shop closed."},
		{"name", "invalid", "Check name."},
		{"name", "invalid", "Check name."},
		{"base", "invalid", "Check item."},
	}
	var e model.Errors[item]
	var states [][2]any
	for _, add := range input {
		switch add[0] {
		case "name":
			e.AddCode(name, add[1], add[2])
		case "inventory_count":
			e.AddCode(count, add[1], add[2])
		case "base":
			e.AddBase(add[1], add[2])
		}
		var checks []bool
		for _, field := range fields {
			checks = append(checks, e.Has(field))
			for _, code := range []string{"blank", "invalid", "closed"} {
				checks = append(checks, e.HasCode(field, code))
			}
		}
		states = append(states, [2]any{e, checks})
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/activemodel/lib", "-I"+root+"/activesupport/lib", "testdata/errors.rb")
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	data, err = json.Marshal(states)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if json.Unmarshal(data, &got) != nil || json.Unmarshal(out, &want) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Grail %s, Rails %s", data, out)
	}
}
