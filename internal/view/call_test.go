package view

import (
	"errors"
	"html/template"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	helpers "github.com/mbriggs/grail/helper"
)

type linkPage struct {
	Label, Path string
	Current     bool
	Count       int
	Rows        []linkRow
	Section     section
	Markup      template.HTML
}

type section string

type linkRow struct{ Name string }

type appHelper struct{ helpers.Base }

func (appHelper) Shout(s string) string { return strings.ToUpper(s) }

func (h appHelper) LinkTo(label helpers.Content, target string, options ...helpers.LinkOptions) (template.HTML, error) {
	return h.Base.LinkTo(label, "/app"+target, options...)
}

type pageReceiver struct{ prefix string }

func (pageReceiver) OnPage(name string) string { return "on " + name }
func (p pageReceiver) Helpers() pageHelper     { return pageHelper{prefix: p.prefix} }

type pageHelper struct {
	prefix string
	helpers.Base
}

func (p pageHelper) Prefix(n int) string { return strings.Repeat(p.prefix, n) }

func render(t *testing.T, src string, receiver any) (string, error) {
	t.Helper()
	page := linkPage{Label: `<b> & "q"`, Path: "/a?b=1&c=2", Current: true, Count: 3, Rows: []linkRow{{"one"}, {"two"}}, Section: "/s", Markup: "<i>"}
	v, err := Compile("page.html.grail", src, reflect.TypeOf(page), reflect.TypeOf(receiver))
	if err != nil {
		return "", err
	}
	out, err := v.Render(page, receiver)
	return string(out), err
}

func TestHelperCall(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		receiver  any
		src, want string
	}{
		{struct{}{}, `{{ LinkTo(data.Label, data.Path) }}`, `<a href="/a?b=1&amp;c=2">&lt;b&gt; &amp; &quot;q&quot;</a>`},
		{struct{}{}, `{{ LinkTo("Edit", "/e", class: ["btn", {on: data.Current, off: false}], data: {turbo_frame: "_top", id: data.Count, ok: true}, tabindex: -1) }}`,
			`<a href="/e" class="btn on" tabindex="-1" data-id="3" data-ok="true" data-turbo-frame="_top">Edit</a>`},
		{struct{}{}, `{{LinkTo("}}", "/e", data: {a: "{"})}}`, `<a href="/e" data-a="{">}}</a>`},
		{struct{}{}, `{% for row in data.Rows %}{% LinkTo("/r", title: row.Name) do %}<i>{{ row.Name }}</i>{% end %}{% end %}`,
			`<a href="/r" title="one"><i>one</i></a><a href="/r" title="two"><i>two</i></a>`},
		{struct{}{}, `{{ ClassNames({nav_item: true, "nav-item": data.Current}) }}`, `nav-item nav_item`},
		{struct{}{}, `{% LinkTo("/r") do %}x{% end %}`, `<a href="/r">x</a>`},
		{struct{}{}, `<p class="{{ ClassNames("a", "a b", data.Label) }}">`, `<p class="a b &lt;b&gt; &amp; &#34;q&#34;">`},
		{appHelper{}, `{{ LinkTo(Shout("hi"), "/x", id: "n") }}`, `<a href="/app/x" id="n">HI</a>`},
		{struct{}{}, `{{ LinkTo("a", data.Section) }}{{ LinkTo("a", data.Section, title: data.Section) }}`, `<a href="/s">a</a><a href="/s" title="/s">a</a>`},
		{appHelper{}, `{{ Shout(data.Section) }}`, `/S`},
		{pageReceiver{"-"}, `{{ OnPage("a") }}`, `on a`},
		{pageReceiver{"-"}, `{{ Prefix(2) }}{{ LinkTo("a", "/b") }}`, `--<a href="/b">a</a>`},
		{struct{}{}, `{{ LinkTo("Edit", "/e", attrs: {type: "text/html", "x-y": "z"}) }}`, `<a href="/e" type="text/html" x-y="z">Edit</a>`},
	} {
		got, err := render(t, test.src, test.receiver)
		if err != nil || got != test.want {
			t.Errorf("%s\n got %s, %v\nwant %s", test.src, got, err, test.want)
		}
	}
}

// A mistake in a call must stop the template from loading.
func TestHelperCallRejected(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		`{{ LinkTo("a", "/b", clas: "x") }}`:                    `LinkTo has no option "clas"`,
		`{{ LinkTo("a", "/b", title: 3) }}`:                     `option "title" expects string`,
		`{{ LinkTo("a", data.Markup) }}`:                        `expects string, got template.HTML`,
		`{{ LinkTo("a", "/b", title: data.Count) }}`:            `option "title" expects string, got int`,
		`{{ LinkTo("a", "/b", tabindex: 1.5) }}`:                `option "tabindex" expects`,
		`{{ LinkTo("a", "/b", title: "x", title: "y") }}`:       `duplicate option "title"`,
		`{{ LinkTo("a", "/b", data: {a_b: "x", "a-b": "y"}) }}`: `duplicate option "a-b"`,
		`{{ LinkTo("a", title: "x", "/b") }}`:                   `expected name: value`,
		`{{ LinkTo("a") }}`:                                     `wrong argument count for LinkTo`,
		`{{ LinkTo("a", "/b", "c") }}`:                          `wrong argument count for LinkTo`,
		`{{ LinkTo("a", data.Missing) }}`:                       `unknown field Missing`,
		`{{ LinkTo("a" "b", title: "x") }}`:                     `missing ','`,
		`{{ linkTo("a", "/b") }}`:                               `unknown function linkTo`,
		`{{ Nothing("a") }}`:                                    `unknown helper Nothing`,
		`{{ LinkOptions{Title: "x"} }}`:                         `unexpected {`,
		`{{ dict{} }}`:                                          `unexpected {`,
		`{{ data.Rows[0] }}`:                                    `unexpected [`,
		`{{ LinkTo("a", "/b", data: {x: [1, 2}) }}`:             `unexpected }`,
		`<p title="{% LinkTo("/r") do %}x{% end %}">`:           `block requires HTML element content`,
		`{% ClassNames("a") do %}x{% end %}`:                    `invalid block signature`,
		`{{ title: "x" }}`:                                      `expects a method call`,
		`{{ LinkTo("a", "\q", title: "x") }}`:                   `unknown escape`,
		`{{ NumberToCurrency(data.Current) }}`:                  `expects`,
		`{{ NumberToCurrency(true) }}`:                          `expects`,
		`{{ NumberToCurrency(data.Rows) }}`:                     `expects`,
		`{{ NumberToCurrency({amount: 1}) }}`:                   `expects`,
		`{{ NumberToCurrency([1, 2]) }}`:                        `expects`,
		`{{ SafeJoin("abc", ",") }}`:                            `expects`,
		`{{ SafeJoin(data.Count, ",") }}`:                       `expects`,
		`{{ TimeAgoInWords("yesterday") }}`:                     `expects`,
		`{{ TimeAgoInWords(data.Label) }}`:                      `expects`,
		`{{ LinkTo(data.Rows, "/b") }}`:                         `expects`,
		`{{ LinkTo(["a"], "/b") }}`:                             `expects`,
		`{{ LinkTo("a", "/b", class: true) }}`:                  `expects`,
		`{{ LinkTo("a", data.Path, attrs: {onclick: "x"}) }}`:   `onclick`,
		`{{ LinkTo("a", data.Path, attrs: {href: "/x"}) }}`:     `href`,
		`{{ LinkTo("a", "javascript:x") }}`:                     `links accept`,
		`{{ ContentTag("script", "x") }}`:                       `cannot write`,
		`{{ NumberWithPrecision(1, precision: 200) }}`:          `precision must be`,
		`{{ NumberToCurrency(1e309) }}`:                         `expects`,
	} {
		_, err := Compile("page.html.grail", src, reflect.TypeFor[linkPage](), reflect.TypeFor[struct{}]())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", src, err, want)
		}
	}
	if err := Lint("x.text.grail", `{{ ClassNames("a", data.B) }}`); err != nil {
		t.Error(err)
	}
	if _, err := Load(fstest.MapFS{"x.text.grail": {Data: []byte(`{{ LinkTo("a", "/b") }}`)}}, Text[struct{}, string]("x.text.grail")); err == nil || !strings.Contains(err.Error(), "returns HTML") {
		t.Error("text template accepted HTML", err)
	}
}

// Requests share a compiled template, so a call may not reuse a map or slice.
func TestHelperOptionsAreFresh(t *testing.T) {
	t.Parallel()
	v, err := Compile("page.html.grail", `{{ view.Mark(data: {a: "1"}) }}`, reflect.TypeFor[string](), reflect.TypeFor[marker]())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out, err := v.Render("", marker{}); err != nil || out != "1" {
			t.Fatal(out, err)
		}
	}
}

type marker struct{}

func (marker) Mark(o helpers.LinkOptions) int {
	o.Data["b"+strconv.Itoa(len(o.Data))] = "x"
	return len(o.Data) - 1
}

func TestFormatHelperCall(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		`{{LinkTo( "a",data.B , class:"x",data:{turbo_frame:"_top","x.y":[1,-2]} )}}`: `{{ LinkTo("a", data.B, class: "x", data: {turbo_frame: "_top", "x.y": [1, -2]}) }}`,
		`{%LinkTo("/a",for:"x") do%}b{%end%}`:                                         `{% LinkTo("/a", for: "x") do %}b{% end %}`,
		`{% if data.A && view.F(a: true) %}{% end %}`:                                 `{% if data.A && view.F(a: true) %}{% end %}`,
		`{% if !(view.F(a:true)==view.G( b:1 )) %}{% end %}`:                          `{% if !(view.F(a: true) == view.G(b: 1)) %}{% end %}`,
	} {
		got, err := Format("x.html.grail", src)
		if err != nil || got != want {
			t.Errorf("got %s, %v\nwant %s", got, err, want)
		}
		if again, err := Format("x.html.grail", got); err != nil || again != got {
			t.Errorf("unstable: %s, %v", again, err)
		}
	}
}

func TestLintHelperCall(t *testing.T) {
	t.Parallel()
	if err := Lint("x.html.grail", `{{ LinkTo("a", data.B, class: ["x"], data: {n: 1, on: true}) }}`); err != nil {
		t.Error(err)
	}
	for _, src := range []string{
		`{{ LinkTo("a", "/b", data: {online: true, on: 1}, class: {online: data.C}) }}`,
		`{{ ClassNames({online: true}) }}`,
	} {
		if err := Lint("x.html.grail", src); err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
	for src, want := range map[string]string{
		`{{ LinkTo("a", "/b", onclick: "x()") }}`:          "event handler",
		`{{ LinkTo("a", "/b", attrs: {onclick: "x()"}) }}`: "event handler",
		`{{ LinkTo("a", "/b", title: missing) }}`:          "unknown name missing",
		`{{ LinkTo("a", data.b) }}`:                        "unexported member b",
		`{{ LinkTo("a", -data.B) }}`:                       "unsupported expression",
	} {
		if err := Lint("x.html.grail", src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", src, err)
		}
	}
}

func TestJoinedText(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		`{{ LinkTo("Edit " + data.Label, "/n/" + data.Count, title: "#" + data.Count + "!") }}`: `<a href="/n/3" title="#3!">Edit &lt;b&gt; &amp; &quot;q&quot;</a>`,
		`{{ LinkTo("Next", "/a?page="+data.Count) }}`:                                           `<a href="/a?page=3">Next</a>`,
		`{{ LinkTo("a", "/b", hidden: data.Count > 2 && data.Current) }}`:                       `<a href="/b" hidden="hidden">a</a>`,
		`{{ LinkTo("Ready? a="+data.Label, "/b") }}`:                                            `<a href="/b">Ready? a=&lt;b&gt; &amp; &quot;q&quot;</a>`,
		`{{ LinkTo("a", "/b", hidden: !(len(data.Rows) == 2)) }}`:                               `<a href="/b">a</a>`,
	} {
		if err := Lint("page.html.grail", src); err != nil {
			t.Errorf("lint %s: %v", src, err)
		}
		formatted, err := Format("page.html.grail", src)
		if err != nil || formatted != src {
			t.Errorf("format %s: %s %v", src, formatted, err)
		}
		if got, err := render(t, src, struct{}{}); err != nil || got != want {
			t.Errorf("%s: %s %v", src, got, err)
		}
	}
	for src, want := range map[string]string{
		`{{ data.Count + data.Count }}`:                             "arithmetic",
		`{{ "<b>" + data.Markup }}`:                                 "joins text",
		`{{ LinkTo("a", "/search?q=" + data.Label) }}`:              "url.Values",
		`{{ LinkTo("a", "/search?a=1&q=" + data.Label) }}`:          "url.Values",
		`{{ LinkTo("a", "/search?" + "q=tag:" + data.Label) }}`:     "url.Values",
		`{{ LinkTo("a", "/search?n=" + data.Count + data.Label) }}`: "url.Values",
		`{{ LinkTo("a", "/b", hidden: data.Label) }}`:               "bool",
		`{{ LinkTo("a", "/b", title: data.Count - 1) }}`:            "unsupported expression",
	} {
		if _, err := render(t, src, struct{}{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", src, err, want)
		}
	}
}

type sized struct{}

type SizeOptions struct {
	Small  int8
	Count  uint8
	Ratio  float32
	Loaded *int
}

func (sized) Sizes(o SizeOptions) string {
	loaded := "none"
	if o.Loaded != nil {
		loaded = strconv.Itoa(*o.Loaded)
	}
	return strconv.Itoa(int(o.Small)) + " " + strconv.Itoa(int(o.Count)) + " " + strconv.FormatFloat(float64(o.Ratio), 'g', -1, 32) + " " + loaded
}

// A number that does not fit its field is a mistake, not a different number.
func TestNumericOption(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		`{{ view.Sizes(small: -128, count: 255, ratio: 0.5, loaded: 0) }}`: "-128 255 0.5 0",
		`{{ view.Sizes(ratio: 2) }}`:                                       "0 0 2 none",
	} {
		if got, err := render(t, src, sized{}); err != nil || got != want {
			t.Errorf("%s: %q %v", src, got, err)
		}
	}
	for _, option := range []string{"small: 128", "small: 1.0", "count: 256", "count: -1", "ratio: 1e99", `small: "1"`, "loaded: 1.5", "loaded: 99999999999999999999"} {
		if _, err := render(t, `{{ view.Sizes(`+option+`) }}`, sized{}); err == nil || !strings.Contains(err.Error(), "expects") {
			t.Errorf("%s: %v", option, err)
		}
	}
}

type namedOptions struct {
	ID       string
	UserID   string
	HTMLText string
}

type named struct{}

func (named) Named(o namedOptions) string { return o.ID + o.UserID + o.HTMLText }

func TestInitialismOption(t *testing.T) {
	t.Parallel()
	if got, err := render(t, `{{ view.Named(id: "a", user_id: "b", html_text: "c") }}`, named{}); err != nil || got != "abc" {
		t.Error(got, err)
	}
}

type member struct{}

func (member) Path(id int64) string  { return "/" + strconv.FormatInt(id, 10) }
func (member) Small(id int32) string { return strconv.Itoa(int(id)) }

func TestWiderInteger(t *testing.T) {
	t.Parallel()
	for src, row := range map[string]any{`{{ view.Path(data) }}`: int32(-7), `{{ view.Path(data) }} `: int16(-7), `{{ view.Path(data) }}  `: -7} {
		v, err := Compile("page.html.grail", src, reflect.TypeOf(row), reflect.TypeFor[member]())
		if err != nil {
			t.Fatal(err)
		}
		if out, err := v.Render(row, member{}); err != nil || strings.TrimSpace(string(out)) != "/-7" {
			t.Error(out, err)
		}
	}
	for src, row := range map[string]any{`{{ view.Small(data) }}`: int64(7), `{{ view.Path(data) }}`: cents(7), `{{ view.Path(data) }} `: uint32(7)} {
		if _, err := Compile("page.html.grail", src, reflect.TypeOf(row), reflect.TypeFor[member]()); err == nil || !strings.Contains(err.Error(), "expects") {
			t.Errorf("%T: %v", row, err)
		}
	}
}

type cents int64

func (c cents) MarshalText() ([]byte, error) {
	return []byte(strconv.FormatFloat(float64(c)/100, 'f', 2, 64)), nil
}

type price struct{ Amount string }

func (p price) String() string { return p.Amount }

type prices struct {
	Cents  cents
	Price  price
	Count  *int
	Markup template.HTML
}

func TestNumberArgument(t *testing.T) {
	t.Parallel()
	count := 4
	page := prices{Cents: 1250, Price: price{"3.5"}, Count: &count}
	src := `{{ NumberToCurrency(data.Cents) }} {{ NumberToCurrency(data.Price) }} {{ NumberToCurrency(data.Count) }}`
	v, err := Compile("page.html.grail", src, reflect.TypeOf(page), reflect.TypeFor[struct{}]())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := v.Render(page, struct{}{}); err != nil || out != "$12.50 $3.50 $4.00" {
		t.Error(out, err)
	}
	if _, err := Compile("page.html.grail", `{{ NumberToCurrency(data.Markup) }}`, reflect.TypeOf(page), reflect.TypeFor[struct{}]()); err == nil {
		t.Error("accepted HTML as a number")
	}
}

type tick struct{}

type TickOptions struct{ Count *int }

func (tick) Tick(o TickOptions) int {
	*o.Count++
	return *o.Count
}

// A helper that changes its option must not change the next visitor's page.
func TestPointerOptionIsFresh(t *testing.T) {
	t.Parallel()
	v, err := Compile("page.html.grail", `{{ view.Tick(count: 0) }}`, reflect.TypeFor[string](), reflect.TypeFor[tick]())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out, err := v.Render("", tick{}); err != nil || out != "1" {
			t.Fatal(out, err)
		}
	}
}

type iconName string

var iconChecks int

func (i iconName) CheckLiteral() error {
	if iconChecks++; i == "nope" {
		return errors.New(`no icon named "nope"`)
	}
	return nil
}

// Its method is on the pointer, which must not hide it.
type sizeName string

func (s *sizeName) CheckLiteral() error {
	if *s != "large" {
		return errors.New("no such size")
	}
	return nil
}

type iconOptions struct {
	Before *iconName
	Also   []iconName
	Size   sizeName
	Titles map[iconName]string
}

type iconHelper struct{ helpers.Base }

func (iconHelper) Icon(name iconName, options ...iconOptions) string { return string(name) }
func (iconHelper) Badge(name iconName) string                        { return string(name) }
func (iconHelper) Chosen() iconName                                  { return "nope" }

// It counts calls, so it doesn't run in parallel.
func TestCheckLiteral(t *testing.T) {
	for src, want := range map[string]string{
		`{% if data.Current %}{% else %}{{ Icon("nope") }}{% end %}`: `Icon argument 1: no icon named "nope"`,
		`{{ Icon("cup", before: "nope") }}`:                          `no icon named "nope"`,
		`{{ Icon("cup", also: ["cup", "nope"]) }}`:                   `no icon named "nope"`,
		`{{ Icon("cup", size: "huge") }}`:                            `no such size`,
		`{{ Icon("cup", titles: {nope: "No"}) }}`:                    `no icon named "nope"`,
		`{{ Badge("nope") }}`:                                        `Badge argument 1: no icon named "nope"`,
		`{{ Icon(data.Label) }}`:                                     `expects view.iconName, got string`,
	} {
		if _, err := Compile("page.html.grail", src, reflect.TypeFor[linkPage](), reflect.TypeFor[iconHelper]()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", src, err, want)
		}
	}
	iconChecks = 0
	v, err := Compile("page.html.grail", `{{ Icon("cup", before: "mug", size: "large") }}{{ Badge(Chosen()) }}{{ Badge("tea") }}`, reflect.TypeFor[linkPage](), reflect.TypeFor[iconHelper]())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out, err := v.Render(linkPage{}, iconHelper{}); err != nil || string(out) != "cupnopetea" {
			t.Fatal(out, err)
		}
	}
	if iconChecks != 3 {
		t.Error("checked", iconChecks, "times, want once for each literal")
	}
}

type status string

func TestNamedText(t *testing.T) {
	t.Parallel()
	v, err := Compile("page.html.grail", `{{ LinkTo(data, "/", class: data, data: {state: data}) }}`, reflect.TypeFor[status](), reflect.TypeFor[struct{}]())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := v.Render(status("paid"), struct{}{}); err != nil || out != `<a href="/" class="paid" data-state="paid">paid</a>` {
		t.Error(out, err)
	}
}

type MailHelper struct {
	helpers.Base
	Origin string
}

func (m MailHelper) NumberToCurrency(helpers.Number, ...helpers.CurrencyOptions) string {
	return m.Origin
}

func TestHelperWithFields(t *testing.T) {
	t.Parallel()
	if got, err := render(t, `{{ NumberToCurrency(1) }}`, MailHelper{Origin: "own"}); err != nil || got != "own" {
		t.Error(got, err)
	}
}

type echoHelper struct{}

func (echoHelper) Echo(s string) string { return s }

// Nested calls must not multiply the work of compiling their arguments.
func TestNestedCalls(t *testing.T) {
	t.Parallel()
	const depth = 60 // Doubling at each level would never finish.
	src := "{{ " + strings.Repeat("Echo(", depth) + "data" + strings.Repeat(")", depth) + " }}"
	v, err := Compile("page.html.grail", src, reflect.TypeFor[section](), reflect.TypeFor[echoHelper]())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := v.Render(section("tea"), echoHelper{}); err != nil || string(out) != "tea" {
		t.Fatal(out, err)
	}
}

type artistRow struct{ Name *string }

type nullablePage struct {
	Name, Blank  *string
	Section      *section
	Artist, Lost *artistRow
	ID, NoID     *int32
}

type nullableReceiver struct{ helpers.Base }

func (nullableReceiver) ArtistPath(id int64) string { return "/artists/" + strconv.FormatInt(id, 10) }
func (nullableReceiver) Credit(a artistRow) string  { return "by " + *a.Name }
func (nullableReceiver) CreditBlock(a artistRow, body func() (template.HTML, error)) (template.HTML, error) {
	text, err := body()
	return template.HTML(*a.Name) + text, err //nolint:gosec // The test's own text.
}

func TestPointerArgument(t *testing.T) {
	t.Parallel()
	name, path, id := "Ana", section("/a"), int32(7)
	page := nullablePage{Name: &name, Section: &path, Artist: &artistRow{Name: &name}, ID: &id}
	for src, want := range map[string]string{ //nolint:gosec // Templates, not credentials.
		`{{ Truncate(data.Name, length: 10) }}|{{ Truncate(data.Blank) }}`:        "Ana|",
		`{{ LinkTo(data.Name, data.Section) }}`:                                   `<a href="/a">Ana</a>`,
		`{{ LinkTo("x", "/x", title: data.Blank) }}`:                              `<a href="/x">x</a>`,
		`{{ Credit(data.Artist) }}, {{ ArtistPath(data.ID) }}`:                    "by Ana, /artists/7",
		`{% Credit(data.Artist) do %}!{% end %}`:                                  "Ana!",
		`{{ "Edit " + data.Name + data.Blank }}`:                                  "Edit Ana",
		`{{ TextOr(data.Blank, "Artist") }} {{ TextOr(data.Artist.Name, "x") }}`:  "Artist Ana",
		`{% if data.Lost != nil %}{{ Credit(data.Lost) }}{% else %}none{% end %}`: "none",
		`{{ Credit(data.Lost) }}`:                                                 "Credit argument 1 is nil",
		`{% Credit(data.Lost) do %}!{% end %}`:                                    "CreditBlock argument 1 is nil",
		`{{ ArtistPath(data.NoID) }}`:                                             "ArtistPath argument 1 is nil",
		`{{ "/artists/" + data.ID }}`:                                             "+ joins text and numbers, got *int32",
		`{{ "/?q=" + data.Name }}`:                                                "is not escaped for a URL",
		`{{ Truncate(data.ID) }}`:                                                 "Truncate argument 1 expects string, got *int32",
	} {
		v, err := Compile("page.html.grail", src, reflect.TypeOf(page), reflect.TypeFor[nullableReceiver]())
		var out template.HTML
		if err == nil {
			out, err = v.Render(page, nullableReceiver{})
		}
		if err != nil && !strings.Contains(err.Error(), want) || err == nil && string(out) != want {
			t.Errorf("%s: %s %v, want %s", src, out, err, want)
		}
	}
}

type listedHelper struct {
	helpers.Base
	prefix string
}

func (listedHelper) Funcs() helpers.Funcs {
	return helpers.Funcs{
		"Credit":     func(a artistRow) string { return "by " + *a.Name },
		"Path":       func(id int64) (string, error) { return "/artists/" + strconv.FormatInt(id, 10), nil },
		"Plain":      strings.ToUpper,
		"Joined":     func(sep string, parts ...string) string { return strings.Join(parts, sep) },
		"Badge":      func(text string, o helpers.LinkOptions) string { return text + " " + o.Title },
		"PanelBlock": func(title string, body func() (template.HTML, error)) (template.HTML, error) { return body() },
		"LinkTo":     strings.ToUpper,
		"Broken":     "text",
	}
}

type listedReceiver struct{}

func (listedReceiver) Helpers() listedHelper { return listedHelper{prefix: "x"} }

func TestListedFunctions(t *testing.T) {
	t.Parallel()
	name, id := "Ana", int32(7)
	page := nullablePage{Name: &name, Artist: &artistRow{Name: &name}, ID: &id}
	for src, want := range map[string]string{ //nolint:gosec // Templates and their output, not credentials.
		`{{ Credit(data.Artist) }} {{ Path(data.ID) }}`:        "by Ana /artists/7",
		`{{ Plain("a") }}{{ Plain(data.Artist.Name) }}`:        "AANA",
		`{{ Joined("-", "a", data.Name) }} {{ Joined("-") }}`:  "a-Ana ",
		`{{ Badge("a", data.Name) }}`:                          "Badge argument 2 expects helper.LinkOptions, got *string",
		`{{ Badge("a", data.Name, data.Name) }}`:               "wrong argument count for Badge",
		`{{ Badge("a", "b") }}`:                                "wrong argument count for Badge",
		`{{ Plain("a", title: "b") }}`:                         "Plain takes no named options",
		`{{ Badge(nil) }}`:                                     "expects string, got nil",
		`{{ MailTo("a", nil, class: nil, data: {a: nil}) }}`:   `<a href="mailto:a">a</a>`,
		`{{ Badge("a", title: "b") }}`:                         "a b",
		`{% Panel("a") do %}<b>{{ Plain("in") }}</b>{% end %}`: "<b>IN</b>",
		`{{ LinkTo("a", "/a") }}`:                              "LinkTo is in Funcs, but view.listedHelper already has a helper with that name",
		`{{ Broken("a") }}`:                                    "Broken in Funcs isn't a function",
		`{{ Credit(data.Name) }}`:                              "Credit argument 1 expects view.artistRow, got *string",
		`{{ Plain() }}`:                                        "wrong argument count for Plain",
		`{{ Missing() }}`:                                      "unknown helper Missing",
	} {
		// A mail template's receiver is the helper itself.
		for _, receiver := range []any{listedReceiver{}, listedHelper{}} {
			v, err := Compile("page.html.grail", src, reflect.TypeOf(page), reflect.TypeOf(receiver))
			var out template.HTML
			if err == nil {
				out, err = v.Render(page, receiver)
			}
			if err != nil && !strings.Contains(err.Error(), want) || err == nil && string(out) != want {
				t.Errorf("%T %s: %s %v, want %s", receiver, src, out, err, want)
			}
		}
	}
}
