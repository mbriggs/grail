package view

import (
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestFormat(t *testing.T) {
	for _, tt := range []struct{ name, src, want string }{
		{"page.html.grail", `{%render "logo"%}`, `{% render "logo" %}`},
		{"mail.text.grail", `{%render "frame" do%}Hi{%end%}`, `{% render "frame" do %}Hi{% end %}`},
		{"page.html.grail", `<main>
{%if data.OK&&len(data.Items)>0%}
{%for i , item in data.Items%}
<input value="{{item.Label("}}", "%}")}}" {%if item.Active%}checked{%end%}>
{%else%}
<br>
{%end%}
{%else if data.Other%}
{%render "card",data do%}
{%view.Form(data) do | a,b |%}
{{a}} {{b}}
{%end%}
{%end%}
{%else%}
{%yield%}
{%end%}
</main>`, `<main>
	{% if data.OK && len(data.Items) > 0 %}
		{% for i, item in data.Items %}
			<input value="{{ item.Label("}}", "%}") }}" {% if item.Active %}checked{% end %}>
		{% else %}
			<br>
		{% end %}
	{% else if data.Other %}
		{% render "card", data do %}
			{% view.Form(data) do |a, b| %}
				{{ a }} {{ b }}
			{% end %}
		{% end %}
	{% else %}
		{% yield %}
	{% end %}
</main>`},
		{"mail.text.grail", "  {%if data.OK%}\r\n {{data}}  \r\n{%end%}", "  {% if data.OK %}\r\n {{ data }}  \r\n{% end %}"},
		{"editor.html.grail", `<form>
<textarea{% if data.Bad %} required{% end %}>
{{data.Body}}</textarea>
</form>`, `<form>
	<textarea{% if data.Bad %} required{% end %}>
{{ data.Body }}</textarea>
</form>`},
		{"safe.grail", "<div>\n<pre>\n  a\n<b>{{data}}</b>\n</pre>\n<script>\nif (a < b) {}\n</script>\n</div>", "<div>\n\t<pre>\n  a\n<b>{{ data }}</b>\n</pre>\n\t<script>\nif (a < b) {}\n</script>\n</div>"},
	} {
		got, err := Format(tt.name, tt.src)
		if err != nil || got != tt.want {
			t.Errorf("%s: %v\n%s", tt.name, err, got)
		}
	}
}

func FuzzFormat(f *testing.F) {
	f.Add("<p>\n{%if data.OK%}\n{{data.Name}}\n{%end%}\n</p>")
	f.Add("{{ `first\n  second` }}")
	f.Fuzz(func(t *testing.T, src string) {
		got, err := Format("test.grail", src)
		if err != nil {
			return
		}
		again, err := Format("test.grail", got)
		testcases.RoundTrip(t, got, again, err)
	})
}
