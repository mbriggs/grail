package model_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"grail/model"
)

type item struct{}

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
