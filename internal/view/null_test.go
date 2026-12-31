package view

import (
	"html/template"
	"reflect"
	"strings"
	"testing"
)

type nullable struct {
	Text  *string
	Count *int
	Done  *bool
	Page  *template.HTML
	Deep  **string
	Any   any
}

func TestNullPrintsNothing(t *testing.T) {
	text, count, done, page := "<a>", 0, false, template.HTML("<b>")
	deep := &text
	var none *string
	full := nullable{&text, &count, &done, &page, &deep, &text}
	const body = "[{{ data.Text }}|{{ data.Count }}|{{ data.Done }}|{{ data.Page }}|{{ data.Deep }}|{{ data.Any }}]"
	typ := reflect.TypeFor[nullable]()
	html, err := Compile("page", body+`<i title="{{ data.Text }}"></i><script>f({{ data.Count }})</script>`, typ, nil)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := (&compiler{name: "mail", src: body}).compileText(typ, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		data       nullable
		html, text string
	}{
		{nullable{}, `[|||||]<i title=""></i><script>f( null )</script>`, "[|||||]"},
		{nullable{Deep: &none, Any: new(any)}, `[|||||]<i title=""></i><script>f( null )</script>`, "[|||||]"},
		{full, `[&lt;a&gt;|0|false|<b>|&lt;a&gt;|&lt;a&gt;]<i title="&lt;a&gt;"></i><script>f( 0 )</script>`, "[<a>|0|false|<b>|<a>|<a>]"},
	} {
		if got, err := html.Render(tt.data, nil); err != nil || string(got) != tt.html {
			t.Errorf("%v\n%s\n%s", err, got, tt.html)
		}
		var mail strings.Builder
		if err := plain.Execute(&mail, map[string]any{"Data": tt.data}); err != nil || mail.String() != tt.text {
			t.Errorf("%v\n%s\n%s", err, mail.String(), tt.text)
		}
	}
}
