package helper_test

import (
	"errors"
	"html/template"
	"strings"
	"testing"

	"github.com/mbriggs/grail/helper"
)

func TestTurboButton(t *testing.T) {
	t.Parallel()
	var h helper.Base
	got, err := h.TurboButtonTo("<Delete>", "/reviews/1", helper.ButtonOptions{Method: "delete", FormClass: "inline", Attrs: helper.Attrs{Class: "danger"}})
	const want = `<form action="/reviews/1" method="post" data-turbo="true" class="inline"><input type="hidden" name="_method" value="DELETE"><button type="submit" class="danger">&lt;Delete&gt;</button></form>`
	if err != nil || string(got) != want {
		t.Fatal(got, err)
	}
	got, err = h.TurboButtonToBlock("/reviews", helper.ButtonOptions{}, func() (template.HTML, error) { return "<b>Add</b>", nil })
	if err != nil || strings.Contains(string(got), "_method") || !strings.Contains(string(got), "<b>Add</b></button>") {
		t.Fatal(got, err)
	}
	for action, method := range map[string]string{"https://example.org/x": "", "//example.org": "", "/a": "get", "/b": "trace"} {
		if out, err := h.TurboButtonTo("x", action, helper.ButtonOptions{Method: method}); err == nil {
			t.Error("accepted", action, method, out)
		}
	}
}

var errTest = errors.New("test")

func TestButtonParams(t *testing.T) {
	t.Parallel()
	var h helper.Base
	pressed, place := false, (*int64)(nil)
	options := helper.ButtonOptions{
		Method:  "patch",
		Params:  map[string]any{"ids[]": []int64{3, 1}, "featured": "0", "place": place, "note": "", "all": true},
		Content: "<svg></svg>", FormClass: "inline",
		Form:  helper.Attrs{Class: "menu", Data: map[string]any{"keeps_edits": true}},
		Attrs: helper.Attrs{Autofocus: true, Aria: map[string]any{"pressed": &pressed}},
	}
	const want = `<form action="/featured" method="post" data-turbo="true" class="inline menu" data-keeps-edits="true"><input type="hidden" name="_method" value="PATCH">` +
		`<input type="hidden" name="all" value="true"><input type="hidden" name="featured" value="0"><input type="hidden" name="ids[]" value="3"><input type="hidden" name="ids[]" value="1"><input type="hidden" name="note" value="">` +
		`<button type="submit" autofocus="autofocus" aria-pressed="false"><svg></svg>&lt;Save&gt;</button></form>`
	for range 2 { // An app may keep one value for many buttons.
		if got, err := h.TurboButtonTo("<Save>", "/featured", options); err != nil || string(got) != want {
			t.Fatal(got, err)
		}
	}
	for _, o := range []helper.ButtonOptions{
		{Params: map[string]any{"_method": "delete"}},
		{Params: map[string]any{"authenticity_token": "x"}},
		{Params: map[string]any{"": "x"}},
		{Params: map[string]any{"a": struct{}{}}},
		{Form: helper.Attrs{Data: map[string]any{"turbo": false}}},
		{Form: helper.Attrs{Other: map[string]any{"method": "get"}}},
		{Attrs: helper.Attrs{Other: map[string]any{"type": "button"}}},
	} {
		if got, err := h.TurboButtonTo("x", "/a", o); err == nil {
			t.Error("accepted", got)
		}
	}
}
