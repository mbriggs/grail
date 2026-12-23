package web_test

import (
	"net/url"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

func TestFormAdditionalErrors(t *testing.T) {
	type item struct{}
	count := arel.Column[*item, int64]("count")
	name := model.Field[item, string]("name")
	f := web.NewForm[item]("item", "/items", 0, url.Values{"item[count]": {"broken"}, "item[name]": {"Tea"}})
	web.Integer(&f, count, "Count", 0)
	web.Text(&f, name, "Name", "")
	if f.OK() || len(f.Issues) != 1 {
		t.Fatal(f.Issues)
	}
	parse := f.Issues[0]
	var issues model.Errors[item]
	issues.Add(count, "Count must be positive")
	issues.AddCode(name, "taken", "Already used")
	f.AddErrors(issues)
	if f.OK() || len(f.Issues) != 2 || f.Issues[0] != parse || !f.Issues[1].Matches(name, "taken") || f.Issues[1].Matches(count, "taken") || f.Fields[1].Error != "Already used" {
		t.Fatal(f.Issues)
	}
	var base model.Errors[item]
	base.AddBase("conflict", "Try again")
	f.AddErrors(base)
	if len(f.Summary) != 1 || !f.Issues[2].Matches(nil, "conflict") {
		t.Fatal(f.Issues)
	}
	// Valid domain input must not hide an error found earlier.
	f.AddErrors(model.Errors[item]{})
	f.Localize(func(model.Issue) string { return "Réessayez" })
	for range 2 {
		if f.OK() || len(f.Issues) != 3 || f.Issues[0] != parse || !slices.Equal(f.Summary, []string{"Réessayez"}) || f.Fields[1].Error != "Réessayez" {
			t.Fatal(f.Issues, f.Summary)
		}
	}
}
