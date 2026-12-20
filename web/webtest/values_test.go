package webtest_test

import (
	"net/http/httptest"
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
