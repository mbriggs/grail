package helper_test

import (
	"database/sql/driver"
	"errors"
	"html/template"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/helper"
)

var h helper.Base

// Text from a visitor must never become a script, an event handler or a tag.
func TestUnsafeLink(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"javascript:alert(1)", "JaVaScRiPt:alert(1)", " javascript:alert(1)", "java\nscript:alert(1)", "\x01javascript:alert(1)", "data:text/html,x", "vbscript:x"} {
		if out, err := h.LinkTo("x", target); err == nil {
			t.Errorf("%q: %s", target, out)
		}
	}
	for _, target := range []string{"", "/a:b", "?q=a:b", "#a:b", "a/b:c", "https://example.org", "HTTPS://example.org", "tel:+1"} {
		if _, err := h.LinkTo("x", target); err != nil {
			t.Errorf("%q: %v", target, err)
		}
	}
	for name, o := range map[string]helper.Attrs{
		"handler":     {Other: map[string]any{"onclick": "x"}},
		"handlerCase": {Other: map[string]any{"OnClick": "x"}},
		"breakout":    {Data: map[string]any{`a"><script>`: "x"}},
		"space":       {Other: map[string]any{"a onclick": "x"}},
		"second href": {Other: map[string]any{"HREF": "javascript:x"}},
		"duplicate":   {ID: "a", Other: map[string]any{"id": "b"}},
		"condition":   {Class: map[string]any{"a": "yes"}},
	} {
		if out, err := h.LinkTo("x", "/", helper.LinkOptions{Attrs: o}); err == nil {
			t.Errorf("%s: %s", name, out)
		}
	}
	out, err := h.LinkTo(template.HTML("<b>a</b>"), "/", helper.LinkOptions{Attrs: helper.Attrs{Title: `"><script>`}})
	if err != nil || out != `<a href="/" title="&quot;&gt;&lt;script&gt;"><b>a</b></a>` {
		t.Error(out, err)
	}
}

type decimal struct{ value any }

func (d decimal) Value() (driver.Value, error) { return d.value, nil }

func TestNumberSources(t *testing.T) {
	t.Parallel()
	price := 9.5
	for _, test := range []struct {
		in   any
		want string
	}{
		{decimal{"12.345"}, "$12.35"}, {decimal{[]byte("1")}, "$1.00"}, {decimal{nil}, ""}, {&price, "$9.50"}, {(*float64)(nil), ""}, {nil, ""}, {uint8(7), "$7.00"},
	} {
		if got, err := h.NumberToCurrency(test.in); err != nil || got != test.want {
			t.Errorf("%v: %q %v", test.in, got, err)
		}
	}
	huge := 1 << 30
	if _, err := h.NumberWithPrecision(1, helper.PrecisionOptions{Precision: &huge}); err == nil {
		t.Error("accepted an unbounded precision")
	}
	if _, err := h.NumberToCurrency(struct{}{}); err == nil {
		t.Error("accepted a struct")
	}
	if _, err := h.NumberToCurrency(strings.Repeat("9", 5000)); err == nil {
		t.Error("accepted an unbounded number")
	}
}

func TestTimeAgo(t *testing.T) {
	t.Parallel()
	got, err := h.TimeAgoInWords(time.Now().Add(-3 * time.Hour))
	if err != nil || got != "about 3 hours" {
		t.Fatal(got, err)
	}
	if _, err := h.TimeAgoInWords("yesterday"); err == nil {
		t.Fatal("accepted text")
	}
}

func TestClassTokens(t *testing.T) {
	t.Parallel()
	got, err := h.ClassNames(nil, []string{"b a", "b"}, map[string]bool{"z": true, "c": true, "off": false}, []any{"d", 7})
	if err != nil || got != "b a c z d 7" {
		t.Error(got, err)
	}
	for _, bad := range []any{struct{}{}, []any{struct{}{}}, map[string]any{"a": 1}} {
		if got, err := h.ClassNames(bad); err == nil {
			t.Errorf("%T: %q", bad, got)
		}
	}
}

func TestClassErrorNamesClass(t *testing.T) {
	t.Parallel()
	for _, bad := range []any{struct{}{}, map[string]any{"a": 1}} {
		_, err := h.ContentTag("p", "x", helper.TagOptions{Attrs: helper.Attrs{Class: bad}})
		if err == nil || !strings.HasPrefix(err.Error(), `helper: attribute "class": `) || strings.Count(err.Error(), "helper: ") != 1 {
			t.Errorf("%T: %v", bad, err)
		}
	}
}

func TestContentTag(t *testing.T) {
	t.Parallel()
	block := func() (template.HTML, error) { return "<b>x</b>", nil }
	failed := func() (template.HTML, error) { return "", errors.New("lost row") }
	for _, test := range []struct {
		run  func() (template.HTML, error)
		want template.HTML
	}{
		{func() (template.HTML, error) {
			return h.ContentTag("p", "<i>", helper.TagOptions{Attrs: helper.Attrs{ID: "a"}})
		}, `<p id="a">&lt;i&gt;</p>`},
		{func() (template.HTML, error) { return h.ContentTagBlock("turbo-stream", helper.TagOptions{}, block) }, `<turbo-stream><b>x</b></turbo-stream>`},
		{func() (template.HTML, error) {
			return h.TurboFrameTag("cart", helper.FrameOptions{Src: "/cart?a=1&b=2", Loading: "lazy", Refresh: "morph"})
		}, `<turbo-frame id="cart" src="/cart?a=1&amp;b=2" loading="lazy" refresh="morph"></turbo-frame>`},
		{func() (template.HTML, error) { return h.TurboFrameTagBlock("cart", helper.FrameOptions{}, block) }, `<turbo-frame id="cart"><b>x</b></turbo-frame>`},
		{func() (template.HTML, error) { return h.LinkToUnless(true, "<Home>", "/") }, `&lt;Home&gt;`},
		{func() (template.HTML, error) { return h.LinkToUnless(false, "Home", "/") }, `<a href="/">Home</a>`},
	} {
		if got, err := test.run(); err != nil || got != test.want {
			t.Errorf("got %s, %v\nwant %s", got, err, test.want)
		}
	}
	for name, run := range map[string]func() (template.HTML, error){
		"script":      func() (template.HTML, error) { return h.ContentTag("script", "x") },
		"tag name":    func() (template.HTML, error) { return h.ContentTag("p onclick=x", "x") },
		"void body":   func() (template.HTML, error) { return h.ContentTag("br", "x") },
		"content":     func() (template.HTML, error) { return h.ContentTag("p", struct{}{}) },
		"block":       func() (template.HTML, error) { return h.ContentTagBlock("p", helper.TagOptions{}, failed) },
		"frame block": func() (template.HTML, error) { return h.TurboFrameTagBlock("a", helper.FrameOptions{}, failed) },
		"frame ID":    func() (template.HTML, error) { return h.TurboFrameTag("a b") },
		"frame src":   func() (template.HTML, error) { return h.TurboFrameTag("a", helper.FrameOptions{Src: "javascript:x"}) },
	} {
		if got, err := run(); err == nil {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestHumanNumberRejected(t *testing.T) {
	t.Parallel()
	negative := -1
	for name, run := range map[string]func() (string, error){
		"unit": func() (string, error) {
			return h.NumberToHuman(1, helper.HumanOptions{Units: map[string]string{"dozen": "dz"}})
		},
		"precision": func() (string, error) {
			return h.NumberToHuman(1, helper.HumanOptions{PrecisionOptions: helper.PrecisionOptions{Precision: &negative}})
		},
		"type": func() (string, error) { return h.NumberToHuman(struct{}{}) },
	} {
		if got, err := run(); err == nil {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got, err := h.NumberToHuman("many"); err != nil || got != "many" {
		t.Error(got, err)
	}
}

func TestExtremeNumbers(t *testing.T) {
	t.Parallel()
	if got, err := h.NumberToHumanSize("1" + strings.Repeat("0", 400)); err == nil {
		t.Error("accepted a size too large to convert", got)
	}
	// Rails 8.1 drops this minus sign. A refund must not read as a charge.
	precision, significant := 2, true
	o := helper.CurrencyOptions{PrecisionOptions: helper.PrecisionOptions{Precision: &precision, Significant: &significant}}
	if got, err := h.NumberToCurrency("-0.0001", o); err != nil || got != "-$0.00010" {
		t.Error(got, err)
	}
}

// Nullable columns arrive as nil pointers.
func TestNilPointers(t *testing.T) {
	t.Parallel()
	var at *time.Time
	var name *string
	var code *int
	text := "Ann"
	for _, test := range []struct {
		run  func() (template.HTML, error)
		want template.HTML
	}{
		{func() (template.HTML, error) { return h.ContentTag("p", at) }, "<p></p>"},
		{func() (template.HTML, error) { return h.ContentTag("p", name) }, "<p></p>"},
		{func() (template.HTML, error) { return h.ContentTag("p", &text) }, "<p>Ann</p>"},
		{func() (template.HTML, error) {
			return h.ContentTag("p", "", helper.TagOptions{Attrs: helper.Attrs{Class: name, Data: map[string]any{"at": at, "name": &text}, Aria: map[string]any{"label": name}, Other: map[string]any{"for": name}}})
		}, `<p data-name="Ann"></p>`},
	} {
		if got, err := test.run(); err != nil || got != test.want {
			t.Errorf("%s %v, want %s", got, err, test.want)
		}
	}
	if got, err := h.NumberToPhone(5551234, helper.PhoneOptions{CountryCode: code}); err != nil || got != "555-1234" {
		t.Error(got, err)
	}
	if _, err := h.ContentTag("p", "", helper.TagOptions{Attrs: helper.Attrs{Data: map[string]any{"": "x"}}}); err == nil {
		t.Error("accepted an empty data name")
	}
	if _, err := h.ContentTag("meta", "", helper.TagOptions{Attrs: helper.Attrs{Other: map[string]any{"http-equiv": "refresh"}}}); err == nil {
		t.Error("accepted a redirect")
	}
	for _, src := range []string{"//evil.example/x", `\\\\evil.example/x`, "/\\evil.example", "https://evil.example/", "mailto:a@b", " //evil.example/x", "\u00a0//evil.example/x", "/\t/evil.example/x"} {
		if out, err := h.TurboFrameTag("f", helper.FrameOptions{Src: src}); err == nil {
			t.Error("frame loads", src, out)
		}
	}
	if got, err := h.NumberWithDelimiter(" -1234 "); err != nil || got != "-1,234" {
		t.Error(got, err)
	}
	if got, err := h.DistanceOfTimeInWords(time.Time{}, time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)); err != nil || got != "almost 2026 years" {
		t.Error(got, err)
	}
}

func TestBlankConfirmation(t *testing.T) {
	t.Parallel()
	var question *string
	for _, test := range []struct {
		data map[string]any
		want string
	}{
		{map[string]any{"turbo_confirm": "Sure?"}, `<p data-turbo-confirm="Sure?"></p>`},
		{map[string]any{"turbo_confirm": ""}, `<p></p>`},
		{map[string]any{"turbo-confirm": question}, `<p></p>`},
		{map[string]any{"list_filter_value": "", "missing": question}, `<p data-list-filter-value=""></p>`}, // Stimulus reads blank text.
	} {
		if got, err := (helper.Base{}).ContentTag("p", "", helper.TagOptions{Attrs: helper.Attrs{Data: test.data}}); err != nil || string(got) != test.want {
			t.Errorf("%v: %s %v", test.data, got, err)
		}
	}
	// A page can turn off a component's question.
	asked := helper.Attrs{Data: map[string]any{"turbo_confirm": ""}}.WithDefaults(helper.Attrs{Data: map[string]any{"turbo_confirm": "Sure?"}})
	if got, err := (helper.Base{}).ContentTag("p", "", helper.TagOptions{Attrs: asked}); err != nil || got != "<p></p>" {
		t.Error(got, err)
	}
}
