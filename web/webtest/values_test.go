package webtest_test

import (
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestExampleValues(t *testing.T) {
	reference, err := (web.Field{Name: "p[ref]", Kind: "uuid"}).Control()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if _, err := w.WriteString(`<input name="p[outside]"><form><input name="q[other]">` + string(reference) + `
 <input disabled name="p[disabled]"><input type="hidden" name="p[id]">
 <textarea name="p[body]"></textarea><input type="date" name="p[start]">
 <input type="datetime-local" name="p[time]">
 <input type="hidden" name="p[sale]" value="0"><input type="checkbox" name="p[sale]" value="1">
 <input name="p[price]" inputmode="decimal"><input name="p[size]" inputmode="numeric"></form>`); err != nil {
		t.Fatal(err)
	}
	before := w.Body.String()
	got := webtest.ExampleValues(t, w, "p").Encode()
	if got != "p%5Bbody%5D=Example&p%5Bprice%5D=7.5&p%5Bref%5D=3e412227-03b6-486e-9474-e30ceec68ed9&p%5Bsale%5D=0&p%5Bsale%5D=1&p%5Bsize%5D=7&p%5Bstart%5D=2024-02-29&p%5Btime%5D=2024-02-29T12%3A34%3A56.123" || before != w.Body.String() {
		t.Fatal(got)
	}
}

func TestSelectedValue(t *testing.T) {
	w := httptest.NewRecorder()
	w.Body.WriteString(`<form><select name="item[category_id]"><option value="">Choose</option><option value="2" selected>Tea</option></select>
 <select name="item[color]"><option> Dark  blue </option><option>Red</option></select>
 <select name="item[empty]"></select>
 <select multiple name="item[many]"><option selected>Skip</option></select></form>`)
	webtest.AssertValue(t, w, "item[category_id]", "2")
	webtest.AssertValue(t, w, "item[color]", "Dark blue")
	webtest.AssertValue(t, w, "item[empty]", "")
	if got := webtest.ExampleValues(t, w, "item").Encode(); got != "item%5Bcategory_id%5D=2&item%5Bcolor%5D=Dark+blue&item%5Bempty%5D=" {
		t.Fatal(got)
	}
}

func TestSelectDefaults(t *testing.T) {
	w := httptest.NewRecorder()
	w.Body.WriteString(`<form>
 <select name="p[category]"><option disabled>Choose</option><optgroup disabled><option>Sold out</option></optgroup><option value="7">Tea</option></select>
 <select name="p[prompt]"><option value="">Choose</option><option value="7">Tea</option></select>
 <select name="p[old]"><option>Tea</option><option disabled selected>Unavailable</option></select>
 </form>`)
	webtest.AssertValue(t, w, "p[category]", "7")
	webtest.AssertValue(t, w, "p[prompt]", "")
	webtest.AssertValue(t, w, "p[old]", "Unavailable")
}

func TestAttributes(t *testing.T) {
	w := httptest.NewRecorder()
	w.Body.WriteString(`<ul><li data-id="2">b<li DATA-ID="1&amp;">a<li data-id=""><li></ul><template><p data-id="9"></template><p data-id="2">`)
	if got := webtest.Attributes(t, w, "data-ID"); !slices.Equal(got, []string{"2", "1&", "", "2"}) {
		t.Errorf("%q", got)
	}
	if got := webtest.Attributes(t, w, "id"); len(got) != 0 {
		t.Error(got)
	}
}
