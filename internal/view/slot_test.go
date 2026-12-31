package view

import (
	"html/template"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	helpers "github.com/mbriggs/grail/helper"
)

type slotRow struct {
	Title, Meta helpers.Slot
	extra       []string
}

func (r *slotRow) Badge(name string) string {
	r.extra = append(r.extra, name)
	return ""
}

type slotRowOptions struct {
	Panel panelOptions
	Link  helpers.Attrs
}

type panelOptions struct {
	Wide bool
	helpers.Attrs
}

type slotHelper struct{ helpers.Base }

func (slotHelper) RowBlock(o slotRowOptions, block func(*slotRow) (template.HTML, error)) (template.HTML, error) {
	row := &slotRow{}
	if _, err := block(row); err != nil {
		return "", err
	}
	title, err := row.Title.Element("p", helpers.Attrs{Class: "title"})
	if err != nil {
		return "", err
	}
	meta, err := row.Meta.Body()
	if err != nil {
		return "", err
	}
	if !row.Meta.Filled() {
		meta = "none"
	}
	extra, err := helpers.Escape(strings.Join(row.extra, ","))
	if err != nil {
		return "", err
	}
	body := title + "[" + meta + "]" + extra
	if o.Panel.Wide {
		o.Panel.Attrs = o.Panel.WithDefaults(helpers.Attrs{Class: "wide"})
	}
	return helpers.Element("div", body, o.Panel.Attrs)
}

// Swallow drops the error of its block, as a careless component might.
func (slotHelper) SwallowBlock(block func(*slotRow) (template.HTML, error)) (template.HTML, error) {
	_, _ = block(&slotRow{})
	return "ok", nil
}

type plainPanel struct{ Class string }

type badOptions struct{ Panel plainPanel }

func (slotHelper) Bad(badOptions) string { return "" }

type pointerOptions struct{ *helpers.Attrs }

func (slotHelper) Pointer(pointerOptions) string { return "" }

func (slotHelper) UnnamedBlock(block func(*struct{ Title helpers.Slot }) (template.HTML, error)) (template.HTML, error) {
	_, err := block(&struct{ Title helpers.Slot }{})
	return "", err
}

func (slotHelper) ByValueBlock(block func(slotRow) (template.HTML, error)) (template.HTML, error) {
	return block(slotRow{})
}

func TestSlots(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		`{% Row() do |r| %} {% r.Title do %}{{ data.Label }}{% end %} {% end %}`:                                                                `<div><p class="title">&lt;b&gt; &amp; &#34;q&#34;</p>[none]</div>`,
		`{% Row() do |r| %}{% r.Title(class: "big", id: "t") do %}x{% end %}{% end %}`:                                                          `<div><p id="t" class="title big">x</p>[none]</div>`,
		`{% Row() do |r| %}{% r.Meta do %}{% end %}{% end %}`:                                                                                   `<div>[]</div>`,
		`{% Row() do |r| %}{% if data.Current %}{% r.Title do %}a{% end %}{% else %}{% r.Title do %}b{% end %}{% end %}{% end %}`:               `<div><p class="title">a</p>[none]</div>`,
		`{% for row in data.Rows %}{% Row() do |r| %}{% r.Meta do %}{{ row.Name }}{% end %}{% end %}{% end %}`:                                  `<div>[one]</div><div>[two]</div>`,
		`{% Row() do |r| %}{% r.Title do %}{% Row() do |s| %}{% s.Title do %}in{% end %}{% r.Meta do %}out{% end %}{% end %}{% end %}{% end %}`: `<div><p class="title"><div><p class="title">in</p>[none]</div></p>[out]</div>`,
		`{% Row() do |r| %}{{ r.Badge("a") }}{{ r.Badge("b") }}{% end %}`:                                                                       `<div>[none]a,b</div>`,
		`{% Row(panel: {wide: true, class: "p", data: {n: data.Count}}, link: {id: "l"}) do |r| %}{% end %}`:                                    `<div class="wide p" data-n="3">[none]</div>`,
	} {
		if got, err := render(t, src, slotHelper{}); err != nil || got != want {
			t.Errorf("%s\n got %s, %v\nwant %s", src, got, err, want)
		}
	}
}

func TestSlotMistakes(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		// These stop the template from loading.
		`{% Row() do |r| %}{% r.Titel do %}x{% end %}{% end %}`:                            `*view.slotRow has no slot or method Titel. Its slots are Title, Meta`,
		`{% Row() do |r| %}{% r.Title(clas: "x") do %}x{% end %}{% end %}`:                 `Title has no option "clas"`,
		`{% Row() do |r| %}{{ r.Title() }}{% end %}`:                                       `Title is a slot`,
		`{{ Bad(panel: {class: "x"}) }}`:                                                   `ends in Options`,
		`{% Row do |r| %}{% r.Title("x") do %}{% end %}{% end %}`:                          `wrong argument count for Title`,
		`{% Row do |r| %}{% r.Title({class: "x"}) do %}{% end %}{% end %}`:                 `wrong argument count for Title`,
		`{% Row do |r| %}{% r.Meta(id: "m") do %}x{% end %}{% end %}`:                      `no element to put attributes on`,
		`{{ Pointer(id: "x") }}`:                                                           `embed the options by value`,
		`{% Unnamed do |r| %}lost{% end %}`:                                                `content outside its slots`,
		`{% ByValue() do |r| %}{% end %}`:                                                  `must yield a pointer`,
		`{% Row(panel: {wyde: true}) do |r| %}{% end %}`:                                   `has no option "wyde"`,
		`{% Row(panel: {wide: "yes"}) do |r| %}{% end %}`:                                  `option "wide" expects bool`,
		`{% Row(panel: {attrs: {onclick: "x"}}) do |r| %}{% end %}`:                        `event handler "onclick"`,
		`{% if !data.Current %}{% Row() do |r| %}{% r.No do %}{% end %}{% end %}{% end %}`: `no slot or method No`,
		// These depend on the data, so they fail when the page renders.
		`{% Row() do |r| %}{% for row in data.Rows %}{% r.Title do %}x{% end %}{% end %}{% end %}`: `slot Title: the slot is already filled`,
		`{% Row() do |r| %}{% r.Title do %}{% r.Title do %}x{% end %}{% end %}{% end %}`:           `slot Title: the slot is already filled`,
		`{% Row() do |r| %}{% r.Meta do %}{% end %}{% r.Meta do %}x{% end %}{% end %}`:             `slot Meta: the slot is already filled`,
		`{% Row() do |r| %}lost{% end %}`:             `page.html.grail:1:1: view.slotRow has content outside its slots: "lost"`,
		`{% Row() do |r| %}&nbsp;{% end %}`:           `content outside its slots`,
		`{% Swallow() do |r| %}lost{% end %}`:         `content outside its slots`,
		`{% Row() do |r| %}{{ data.Label }}{% end %}`: `content outside its slots`,
	} {
		if got, err := render(t, src, slotHelper{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n got %s, %v\nwant %s", src, got, err, want)
		}
	}
}

type slotCard struct{ Row *slotRow }

// A component's own template reads its slots, and a partial can fill them.
func TestSlotInTemplate(t *testing.T) {
	t.Parallel()
	var card slotCard
	card.Row = &slotRow{}
	src := `{% data.Row.Title do %}<b>x</b>{% end %}{% if data.Row.Title.Filled() %}<p>{{ data.Row.Title }}</p>{% end %}{{ data.Row.Title.Element("h2", class: "t") }}{{ data.Row.Title.Element("i") }}{{ data.Row.Meta }}`
	v, err := Compile("card.html.grail", src, reflect.TypeOf(card), reflect.TypeOf(slotHelper{}))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := v.Render(card, slotHelper{}); err != nil || out != `<p><b>x</b></p><h2 class="t"><b>x</b></h2><i><b>x</b></i>` {
		t.Fatal(out, err)
	}
	if _, err := v.Render(slotCard{}, slotHelper{}); err == nil || !strings.Contains(err.Error(), "component is nil") {
		t.Fatal(err)
	}
}

// Nested options hold maps. Two visitors must not share one.
func TestNestedOptionsAreFresh(t *testing.T) {
	t.Parallel()
	v, err := Compile("page.html.grail", `{{ Mark(panel: {data: {n: 1}}) }}`, reflect.TypeFor[linkPage](), reflect.TypeFor[markHelper]())
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if out, err := v.Render(linkPage{}, markHelper{}); err != nil || out != "1" {
				t.Error(out, err)
			}
		})
	}
	group.Wait()
}

type markHelper struct{ helpers.Base }

func (markHelper) Mark(o slotRowOptions) string {
	o.Panel.Data["seen"] = true
	return strings.Repeat("1", len(o.Panel.Data)-1)
}

// grail lint has no application types, but it can check the attributes in a group.
func TestLintNestedAttributes(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		`{% Row(link: {attrs: {onclick: "x"}}) do |r| %}{% end %}`:        `event handler "onclick"`,
		`{% Row(link: {attrs: {href: "x"}}) do |r| %}{% end %}`:           `"href" is not allowed`,
		`{% Row(link: {data: {a_b: "1", "a-b": "2"}}) do |r| %}{% end %}`: `duplicate option "a-b"`,
	} {
		if err := LintFile("page.html.grail", src, "page.html.grail", nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", src, err)
		}
	}
	// These names are not attributes.
	fine := `{{ ClassNames({only: true}) }}{{ LinkTo("a", "/", class: {online: true}, data: {value: {onhand: 1}}) }}{{ Chart(series: {online: data.Current, "Online price": {one: data.Label}}) }}`
	if err := LintFile("page.html.grail", fine, "page.html.grail", nil); err != nil {
		t.Error(err)
	}
}

func TestSlotInText(t *testing.T) {
	t.Parallel()
	entry := Text[slotHelper, slotCard]("notice.text.grail")
	if _, err := Load(fstest.MapFS{"notice.text.grail": {Data: []byte(`{{ data.Row.Title }}`)}}, entry); err == nil || !strings.Contains(err.Error(), "a slot holds HTML") {
		t.Fatal(err)
	}
}

func TestSlotFormat(t *testing.T) {
	t.Parallel()
	src := "{% Row /* why */ do |r| %}\n{% end %}\n{% Row do |r| %}\n\t{% r.Title do %}x{% end %}\n{% end %}\n"
	if got, err := Format("page.html.grail", src); err != nil || got != src {
		t.Fatal(got, err)
	}
	if err := LintFile("page.html.grail", src, "page.html.grail", nil); err != nil {
		t.Fatal(err)
	}
}

type blocklessHelper struct{ slotHelper }

func (blocklessHelper) Card(string, func() (template.HTML, error)) (template.HTML, error) {
	return "", nil
}
func (blocklessHelper) StatusBlock() string { return "" }

// A helper with only a block form says so when a view leaves the block out.
func TestMissingBlock(t *testing.T) {
	for src, want := range map[string]string{
		`{{ Swallow() }}`:            "Swallow takes a block. Write {% Swallow(...) do %} and {% end %}",
		`{{ view.Swallow() }}`:       "view.Swallow takes a block. Write {% view.Swallow(...) do %}",
		`{{ Card("a") }}`:            "Card takes a block",
		`{{ Status() }}`:             "unknown helper Status",
		`{{ view.Status() }}`:        "unsupported method view.blocklessHelper.Status",
		`{% Status() do %}{% end %}`: "invalid block signature for StatusBlock",
	} {
		_, err := Compile("page", src, reflect.TypeFor[struct{}](), reflect.TypeFor[blocklessHelper]())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", src, err, want)
		}
	}
}
