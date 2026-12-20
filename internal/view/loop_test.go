package view

import (
	"fmt"
	"html/template"
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

type group struct {
	Name  string
	Items []item
}

type catalog struct {
	Groups []group
	Show   bool
}

func TestLoopScope(t *testing.T) {
	const src = `{% for g in data.Groups %}{{ g.Name }}:{% for i in g.Items %}{% view.Guard(data.Show) do %}{% view.Wrap() do |label| %}{{ g.Name }}{{ i.Label(label) }}{% end %}{% end %}{% else %}{% view.Guard(data.Show) do %}empty {{ g.Name }}{% end %}{% end %};{% else %}none{% end %}`
	tpl, err := Compile("list", src, reflect.TypeFor[catalog](), reflect.TypeFor[*helper]())
	if err != nil {
		t.Fatal(err)
	}
	run := testcases.Expect(t, 16)
	for mask := range 16 {
		run(fmt.Sprint(mask), func(t *testing.T) {
			data := catalog{Show: mask&1 != 0}
			if mask&2 != 0 {
				for i, name := range []string{"A", "<B>"} {
					g := group{Name: name}
					if mask&(4<<i) != 0 {
						g.Items = []item{{"x&"}, {"y"}}
					}
					data.Groups = append(data.Groups, g)
				}
			}
			var want strings.Builder
			if len(data.Groups) == 0 {
				want.WriteString("none")
			}
			for _, g := range data.Groups {
				name := template.HTMLEscapeString(g.Name)
				want.WriteString(name + ":")
				if data.Show {
					if len(g.Items) == 0 {
						want.WriteString("empty " + name)
					}
					for _, i := range g.Items {
						want.WriteString(name + template.HTMLEscapeString(i.Name+"<foo>"))
					}
				}
				want.WriteString(";")
			}
			got, err := tpl.Render(data, &helper{})
			if err != nil || string(got) != want.String() {
				t.Fatalf("got %q, %v, want %q", got, err, want.String())
			}
		})
	}
}

func TestLoopValidation(t *testing.T) {
	const start = `{% for g in data.Groups %}`
	const block = `{% view.Guard(data.Show) do %}x{% end %}`
	for _, src := range []string{
		`{% for data in data.Groups %}{% end %}`, `{% for view in data.Groups %}{% end %}`,
		`{% for g in data.Show %}{% end %}`, `{% for g %}{% end %}`,
		start + start + `{% end %}{% end %}`, start + `{% end %}{{ g.Name }}`,
		start + `{% else %}{{ g.Name }}{% end %}`, start + `{% else %}{% else %}{% end %}`,
		start + `{% view.Wrap() do |g| %}{% end %}{% end %}`,
		start + `<a title="` + block + `">x</a>{% end %}`,
		start + `{% else %}<script>` + block + `</script>{% end %}`,
	} {
		if _, err := Compile("list", "π\n  "+src, reflect.TypeFor[catalog](), reflect.TypeFor[*helper]()); err == nil || !strings.Contains(err.Error(), "list:2:") {
			t.Errorf("%s: %v", src, err)
		}
	}
}

// A block can introduce a loop whose body calls another block. Both
// yields and the iteration value must survive the second capture.
func TestLoopBetweenBlocks(t *testing.T) {
	const src = `{% view.Each() do |a, label| %}{% for b in data %}{% view.Guard(b.Show) do %}{{ a.Label(label) }}{{ b.Name }}{% end %}{% end %}{% end %}`
	type row struct {
		Name string
		Show bool
	}
	data := [3]row{{Show: true, Name: "<&"}, {Show: false, Name: "hidden"}, {Show: true, Name: "!"}}
	tpl, err := Compile("array", src, reflect.TypeOf(data), reflect.TypeFor[*helper]())
	if err != nil {
		t.Fatal(err)
	}
	got, err := tpl.Render(data, &helper{})
	if err != nil || got != "aa&lt;&amp;aa!bb&lt;&amp;bb!" {
		t.Fatal(got, err)
	}
}

func TestLoopContext(t *testing.T) {
	const src = `{% for url in data %}<a href="{{ url }}">{{ url }}</a>{% else %}empty{% end %}`
	tpl, err := Compile("links", src, reflect.TypeFor[[]string](), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, renderErr := tpl.Render([]string(nil), nil); renderErr != nil || got != "empty" {
		t.Fatal(got, renderErr)
	}
	got, err := tpl.Render([]string{"javascript:1", "/a?b&c"}, nil)
	if err != nil || got != `<a href="#ZgotmplZ">javascript:1</a><a href="/a?b&amp;c">/a?b&amp;c</a>` {
		t.Fatal(got, err)
	}
}
