package helper_test

import (
	"errors"
	"html/template"
	"strings"
	"testing"

	"github.com/mbriggs/grail/helper"
)

func TestFilterAddress(t *testing.T) {
	t.Parallel()
	const list = "/products?sort=name&q=mug&page=3&tag[]=b&tag[]=a&_method=delete&authenticity_token=x"
	got, err := h.HiddenFields(list, helper.HiddenFieldsOptions{Except: []string{"q", "page"}, Attrs: helper.Attrs{Other: map[string]any{"form": "search"}}})
	const want = `<input type="hidden" name="sort" value="name" form="search"><input type="hidden" name="tag[]" value="b" form="search"><input type="hidden" name="tag[]" value="a" form="search">`
	if err != nil || string(got) != want {
		t.Error(got, err)
	}
	if got, err = h.HiddenFields(`/a?q="><script>`); err != nil || got != `<input type="hidden" name="q" value="&quot;&gt;&lt;script&gt;">` {
		t.Error(got, err)
	}
	if got, err = h.HiddenFields("/products"); err != nil || got != "" {
		t.Error(got, err)
	}
	next, missing := int64(4), (*string)(nil)
	for _, test := range []struct {
		address string
		changes map[string]any
		want    string
	}{
		{"/products?q=mug&page=3#list", map[string]any{"page": &next}, "/products?page=4&q=mug#list"},
		{"/products?q=mug&page=3", map[string]any{"page": nil, "q": missing}, "/products"},
		{"/products", map[string]any{"q": "a&b=c", "new": true, "ids[]": []int64{2, 1}}, "/products?ids%5B%5D=2&ids%5B%5D=1&new=true&q=a%26b%3Dc"},
		{"/products?tag=a&tag=b", map[string]any{"tag": []any{"c", nil}}, "/products?tag=c"},
		{"/products?tag=a", map[string]any{"tag": []string{}}, "/products"},
		{"/products?q=mug", map[string]any{"q": ""}, "/products?q="},
	} {
		if path, err := h.PathWith(test.address, test.changes); err != nil || path != test.want {
			t.Error(path, err, "want", test.want)
		}
	}
	for _, v := range []any{map[string]any{}, struct{}{}, []byte("a"), [][]string{{"a"}}, []any{struct{}{}}} {
		if path, err := h.PathWith("/products", map[string]any{"q": v}); err == nil {
			t.Errorf("sent %T as %s", v, path)
		}
	}
	for _, address := range []string{"/a?q=%zz", "/a%zz"} {
		if path, err := h.PathWith(address, nil); err == nil {
			t.Error("read", address, path)
		}
		if fields, err := h.HiddenFields(address); err == nil {
			t.Error("read", address, fields)
		}
	}
	if fields, err := h.HiddenFields("/a?q=1", helper.HiddenFieldsOptions{Attrs: helper.Attrs{Other: map[string]any{"value": "x"}}}); err == nil {
		t.Error("a caller replaced the value", fields)
	}
}

func TestTurboStream(t *testing.T) {
	t.Parallel()
	row := func() (template.HTML, error) { return "<p>7</p>", nil }
	morph := helper.TurboStreamOptions{Method: "morph"}
	old := helper.TurboStreamOptions{Targets: ".old > b"}
	for _, test := range []struct {
		action, target string
		options        helper.TurboStreamOptions
		block          helper.Block
		want           string
	}{
		{"replace", "status", morph, row, `<turbo-stream action="replace" target="status" method="morph"><template><p>7</p></template></turbo-stream>`},
		{"append", "", old, row, `<turbo-stream action="append" targets=".old &gt; b"><template><p>7</p></template></turbo-stream>`},
		{"remove", "row_7", helper.TurboStreamOptions{}, nil, `<turbo-stream action="remove" target="row_7"></turbo-stream>`},
		{"update", "row_7", helper.TurboStreamOptions{}, nil, `<turbo-stream action="update" target="row_7"><template></template></turbo-stream>`},
		{"refresh", "", morph, nil, `<turbo-stream action="refresh" method="morph"></turbo-stream>`},
		{"replace", "status", helper.TurboStreamOptions{}, nil, "needs its content"},
		{"remove", "row_7", helper.TurboStreamOptions{}, row, "takes no content"},
		{"replace", "#status", helper.TurboStreamOptions{}, row, "without #"},
		{"replace", "a b", helper.TurboStreamOptions{}, row, "without #"},
		{"replace", "", helper.TurboStreamOptions{}, row, "either an ID or a targets"},
		{"remove", "row_7", old, nil, "either an ID or a targets"},
		{"refresh", "list", helper.TurboStreamOptions{}, nil, "stays blank"},
		{"append", "list", morph, row, "no method"},
		{"replace", "list", helper.TurboStreamOptions{Method: "fade"}, row, "no method"},
		{"toast", "list", helper.TurboStreamOptions{}, row, "no \"toast\" stream"},
		{"toast", "list", helper.TurboStreamOptions{}, nil, "no \"toast\" stream"},
	} {
		var got template.HTML
		var err error
		if test.block != nil {
			got, err = h.TurboStreamBlock(test.action, test.target, test.options, test.block)
		} else {
			got, err = h.TurboStream(test.action, test.target, test.options)
		}
		if strings.HasPrefix(test.want, "<") && (err != nil || string(got) != test.want) || !strings.HasPrefix(test.want, "<") && (err == nil || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s %q: %s %v, want %s", test.action, test.target, got, err, test.want)
		}
	}
	if got, err := h.TurboStreamBlock("replace", "a", helper.TurboStreamOptions{}, func() (template.HTML, error) { return "", errTest }); !errors.Is(err, errTest) {
		t.Error(got, err)
	}
}
