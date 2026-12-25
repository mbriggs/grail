package helper_test

import (
	"html/template"
	"strings"
	"testing"

	"github.com/mbriggs/grail/helper"
)

func TestAttrsWithDefaults(t *testing.T) {
	t.Parallel()
	three := 3
	for name, test := range map[string]struct {
		given, own helper.Attrs
		want       string
	}{
		"missing":       {helper.Attrs{}, helper.Attrs{Class: "a", Role: "menu", TabIndex: &three, Data: map[string]any{"x": 1}}, `<p class="a" role="menu" tabindex="3" data-x="1"></p>`},
		"class":         {helper.Attrs{Class: []string{"b", "a"}}, helper.Attrs{Class: "a"}, `<p class="a b"></p>`},
		"caller wins":   {helper.Attrs{Role: "x", Aria: map[string]any{"label": "Mine"}}, helper.Attrs{Role: "y", Aria: map[string]any{"label": "Own", "busy": false}}, `<p role="x" aria-busy="false" aria-label="Mine"></p>`},
		"dash":          {helper.Attrs{Data: map[string]any{"a-b": "1"}}, helper.Attrs{Data: map[string]any{"a_b": "2"}}, `<p data-a-b="1"></p>`},
		"other wins":    {helper.Attrs{Other: map[string]any{"ROLE": "x", "aria-label": "Mine"}}, helper.Attrs{Role: "y", Aria: map[string]any{"label": "Own"}}, `<p ROLE="x" aria-label="Mine"></p>`},
		"typed wins":    {helper.Attrs{Title: "x"}, helper.Attrs{Other: map[string]any{"title": "y"}}, `<p title="x"></p>`},
		"turned off":    {helper.Attrs{Other: map[string]any{"disabled": false}}, helper.Attrs{Disabled: true}, `<p></p>`},
		"nil turns off": {helper.Attrs{Aria: map[string]any{"label": nil}}, helper.Attrs{Aria: map[string]any{"label": "Own"}}, `<p></p>`},
		"other class":   {helper.Attrs{Other: map[string]any{"class": "b"}}, helper.Attrs{Class: "a"}, `<p class="a b"></p>`},
		"class off":     {helper.Attrs{Other: map[string]any{"class": false}}, helper.Attrs{}, `<p></p>`},
		"own class off": {helper.Attrs{Class: "a"}, helper.Attrs{Other: map[string]any{"class": false}}, `<p class="a"></p>`},
		"nothing":       {helper.Attrs{}, helper.Attrs{}, `<p></p>`},
	} {
		if got, err := helper.Element("p", "", test.given.WithDefaults(test.own)); err != nil || string(got) != test.want {
			t.Errorf("%s: %s, %v, want %s", name, got, err, test.want)
		}
	}
	// One input that names its class twice is a mistake.
	given := helper.Attrs{Class: "c", Other: map[string]any{"class": "b"}}
	if _, err := helper.Element("p", "", given.WithDefaults(helper.Attrs{Class: "a"})); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Error(err)
	}
	given = helper.Attrs{Other: map[string]any{"class": "b", "CLASS": "c"}}
	if _, err := helper.Element("p", "", given.WithDefaults(helper.Attrs{})); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Error(err)
	}
}

// A component keeps its defaults in a package variable that every request reads.
func TestWithDefaultsCopies(t *testing.T) {
	t.Parallel()
	own := helper.Attrs{Data: map[string]any{"a": 1}, Class: []any{"a"}}
	given := helper.Attrs{Data: map[string]any{"b": 1}}
	one := 1
	own.TabIndex = &one
	out := given.WithDefaults(own)
	out.Data["c"] = 1
	*out.TabIndex = 2
	if one != 1 || len(own.Data) != 1 || len(given.Data) != 1 || len(own.Class.([]any)) != 1 {
		t.Fatal(own, given)
	}
}

func TestEscape(t *testing.T) {
	t.Parallel()
	name := "<Ada>"
	for _, test := range []struct {
		in   any
		want template.HTML
	}{{"<b>", "&lt;b&gt;"}, {template.HTML("<b>"), "<b>"}, {&name, "&lt;Ada&gt;"}, {nil, ""}, {3, "3"}} {
		if got, err := helper.Escape(test.in); err != nil || got != test.want {
			t.Errorf("%v: %s, %v", test.in, got, err)
		}
	}
	if out, err := helper.Escape(struct{}{}); err == nil || out != "" {
		t.Error(out, err)
	}
}

// A slot's attributes are written or reported, never lost.
func TestSlotAttributes(t *testing.T) {
	t.Parallel()
	var slot helper.Slot
	given := helper.SlotOptions{Attrs: helper.Attrs{ID: "open"}}
	if _, err := slot.FillBlock(given, func() (template.HTML, error) { return "<b>Open</b>", nil }); err != nil {
		t.Fatal(err)
	}
	if out, err := slot.Body(); err == nil {
		t.Errorf("lost the attributes: %s", out)
	}
	if out, err := slot.Element("p", helper.Attrs{Class: "a"}); err != nil || out != `<p id="open" class="a"><b>Open</b></p>` {
		t.Error(out, err)
	}
	body, attrs := slot.Content()
	if out, err := h.LinkTo(body, "/items", helper.LinkOptions{Attrs: attrs}); err != nil || out != `<a href="/items" id="open"><b>Open</b></a>` {
		t.Error(out, err)
	}
}
