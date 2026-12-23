package helper_test

import (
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
