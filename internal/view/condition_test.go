package view

import (
	"errors"
	"fmt"
	"html/template"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/testcases"
)

type decisions struct {
	calls string
	flags int
}

func (d *decisions) Check(name string) bool {
	d.calls += name
	return d.flags&(1<<(name[0]-'a')) != 0
}

func (d *decisions) Fail() (bool, error) { return false, errFailed }

func TestConditionalEvaluation(t *testing.T) {
	const src = `{% if view.Check("a") || view.Check("b") && !view.Check("c") %}first{% else if (view.Check("a") || view.Check("c")) && view.Check("d") %}second{% else if view.Check("d") %}third{% else %}last{% end %}`
	tpl, err := Compile("branches", src, reflect.TypeFor[int](), reflect.TypeFor[*decisions]())
	if err != nil {
		t.Fatal(err)
	}
	run := testcases.Expect(t, 16)
	for flags := range 16 {
		run(fmt.Sprint(flags), func(t *testing.T) {
			oracle, receiver := decisions{flags: flags}, decisions{flags: flags}
			var want template.HTML
			if oracle.Check("a") || oracle.Check("b") && !oracle.Check("c") {
				want = "first"
			} else if (oracle.Check("a") || oracle.Check("c")) && oracle.Check("d") {
				want = "second"
			} else if oracle.Check("d") {
				want = "third"
			} else {
				want = "last"
			}
			got, err := tpl.Render(flags, &receiver)
			if err != nil || got != want || receiver.calls != oracle.calls {
				t.Fatalf("got %s (%s), %v, want %s (%s)", got, receiver.calls, err, want, oracle.calls)
			}
		})
	}
}

func TestConditionalFailure(t *testing.T) {
	tpl, err := Compile("guard", `before{% if data && view.Fail() %}after{% end %}`, reflect.TypeFor[bool](), reflect.TypeFor[*decisions]())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := tpl.Render(false, &decisions{}); err != nil || got != "before" {
		t.Fatal(got, err)
	}
	if got, err := tpl.Render(true, &decisions{}); !errors.Is(err, errFailed) || got != "" {
		t.Fatal(got, err)
	}
}

type optional struct {
	Entry *item
	Rows  []string
	Count int64
}

func TestPresence(t *testing.T) {
	const src = `{% if data.Entry != nil && data.Entry.Name != "" %}N{% end %}{% if data.Rows == nil %}missing{% else if len(data.Rows) > 0 %}{{ len(data.Rows) }}{% else %}empty{% end %}{% if data.Count > 0 %}+{% else if data.Count == 0 %}0{% else %}-{% end %}`
	tpl, err := Compile("presence", src, reflect.TypeFor[optional](), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		want template.HTML
		data optional
	}{
		{data: optional{}, want: "missing0"},
		{data: optional{&item{}, []string{}, -1}, want: "empty-"},
		{data: optional{&item{"tea"}, []string{"a", "b"}, 1}, want: "N2+"},
	} {
		if got, err := tpl.Render(tc.data, nil); err != nil || got != tc.want {
			t.Errorf("got %q, %v, want %q", got, err, tc.want)
		}
	}
}

func TestInvalidCondition(t *testing.T) {
	for _, src := range []string{
		`{% else if data.Count > 0 %}`, `{% if data.Rows == nil %}{% else %}{% else if data.Rows == nil %}{% end %}`,
		`{% for row in data.Rows %}{% else if data.Rows == nil %}{% end %}`,
		`{% if data.Rows == nil %}{% else if data.Entry %}{% end %}`,
		`{% if data.Count != 0 || data.Rows %}{% end %}`, `{% if !data.Count %}{% end %}`,
		`{% if data.Rows != 0 %}{% end %}`, `{% if data.Count == nil %}{% end %}`,
		`{% if data.Count != "" %}{% end %}`, `{% if data.Entry > nil %}{% end %}`,
		`{% if len(data.Entry) > 0 %}{% end %}`, `{{ len() }}`, `{{ len(data.Rows...) }}`,
	} {
		if _, err := Compile("reject", "first\n  "+src, reflect.TypeFor[optional](), nil); err == nil || !strings.Contains(err.Error(), "reject:2:") {
			t.Errorf("accepted or misplaced %q: %v", src, err)
		}
	}
}

func TestRailsElsif(t *testing.T) {
	for _, word := range []string{"elsif", "elseif", "elif"} {
		_, err := Compile("rails", "{% if data.Rows == nil %}{% "+word+" data.Count > 0 %}{% end %}", reflect.TypeFor[optional](), nil)
		if err == nil || !strings.Contains(err.Error(), "use else if") {
			t.Error(word, err)
		}
	}
}

func TestConditionalReload(t *testing.T) {
	type visible bool
	type input struct {
		Other *visible
		Show  visible
	}
	const page Entry[struct{}, input] = "product.html.grail"
	files := fstest.MapFS{"product.html.grail": {Data: []byte(`{% if data.Show %}show{% else if data.Other != nil %}present{% end %}`)}}
	set, err := Load(files, page)
	if err != nil {
		t.Fatal(err)
	}
	old := set.Snapshot()
	for _, test := range []struct{ expr, reason string }{
		{"data.Other", "condition requires bool"},
		{"data.Available()", "Available"},
		{"data.Show || data.Missing", "Missing"},
	} {
		files["product.html.grail"].Data = []byte("{% if data.Show %}safe\n  {% else if " + test.expr + " %}bad{% end %}")
		err := set.Reload(files)
		if err == nil || !strings.Contains(err.Error(), "product.html.grail:2:3") || !strings.Contains(err.Error(), test.reason) || set.Snapshot() != old {
			t.Fatalf("%s: %v", test.expr, err)
		}
	}
	off := visible(false)
	if got, err := page.Render(set.Snapshot(), struct{}{}, input{Other: &off}); err != nil || got != "present" {
		t.Fatal(got, err)
	}
}

func TestStringConditions(t *testing.T) {
	type kind string
	const src = `{% if data == "a\"b" %}quoted{% else if data != "tea" %}{{ data }}{% end %}`
	if err := Lint("kind.html.grail", src); err != nil {
		t.Fatal(err)
	}
	tpl, err := Compile("kind", src, reflect.TypeFor[kind](), nil)
	if err != nil {
		t.Fatal(err)
	}
	for input, want := range map[kind]template.HTML{`a"b`: "quoted", "tea": "", "<b>": "&lt;b&gt;"} {
		if got, err := tpl.Render(input, nil); err != nil || got != want {
			t.Errorf("%q rendered %q, %v, want %q", input, got, err, want)
		}
	}
	if _, err := Compile("kind", src, reflect.TypeFor[int](), nil); err == nil {
		t.Fatal("accepted integer compared to a string")
	}
	const order = `{% if data > "tea" %}bad{% end %}`
	if Lint("kind.html.grail", order) == nil {
		t.Fatal("accepted string ordering")
	}
}

func TestIntegerConditions(t *testing.T) {
	if fitsInteger(reflect.TypeFor[uint64](), -1) {
		t.Fatal("negative integer fits an unsigned field")
	}
	type count uint8
	type input struct {
		Rows   []int
		Count  count
		Signed int8
	}
	typ := reflect.TypeFor[input]()
	const src = `{% if data.Count == 255 %}max{% end %}{% if data.Signed != 1 %}!{% end %}{% if len(data.Rows) > 2 %}many{% end %}{% if len(data.Rows) >= 3 && data.Signed < 0 %}negative{% end %}{% if len(data.Rows) <= 0 %}empty{% end %}`
	tpl, err := Compile("counts", src, typ, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		want template.HTML
		data input
	}{
		{data: input{Count: 255, Signed: -1, Rows: make([]int, 3)}, want: "max!manynegative"},
		{data: input{Count: 0, Signed: 1, Rows: make([]int, 2)}, want: ""},
		{data: input{}, want: "!empty"},
	} {
		if got, err := tpl.Render(tc.data, nil); err != nil || got != tc.want {
			t.Errorf("got %q, %v, want %q", got, err, tc.want)
		}
	}
	for _, condition := range []string{"data.Count == 256", "data.Signed > 128", "data.Rows != 1", "data.Rows <= nil", "data.Count == 01", "data.Count == 0x1", "data.Count == 1_0", "data.Count == 9223372036854775808"} {
		if _, err := Compile("counts", "{% if "+condition+" %}x{% end %}", typ, nil); err == nil {
			t.Errorf("accepted %s", condition)
		}
	}
}
