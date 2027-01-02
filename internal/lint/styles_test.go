package lint

import (
	"fmt"
	"strings"
	"testing"
)

func styleProblems(t *testing.T, files map[string]string, sheet string) string {
	t.Helper()
	var s Styles
	for name, src := range files {
		s.Add(name, []byte(src))
	}
	s.Add("app.css", []byte(sheet))
	var found []string
	for _, p := range s.Check([]byte(sheet)) {
		rule, _, _ := strings.Cut(strings.TrimPrefix(p.Message, "["), "]")
		line := strings.Split(sheet, "\n")[p.Line-1]
		name := cssName.FindString(strings.TrimPrefix(string([]rune(line)[p.Column-1:]), "."))
		found = append(found, fmt.Sprintf("%s %d %s", rule, p.Line, name))
	}
	return strings.Join(found, ", ")
}

func TestUnusedClass(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"show.html.grail": `<!-- <p class="commented"> --><button class="save {% if data.Current == "x" %}chosen{% end %} sm:flex" role="search">row</button>
<i class=plain data-size="4">isn't</i>{{ LinkTo("Edit", p, class: ["btn", {active: data.Current}]) }}`,
		"page.go":          "package web\n// old\nvar name = `big` + \"step-\"\nfunc row() {}",
		"page.js":          "// gone\nconst bar = 1; el.classList.add('open'); el.innerHTML = `<b class=\"bold\">\n</b>`; /'/.test(x)\nel.className = \"late\"",
		"highlight.min.js": `x="bundled"`, "records.gen.go": "package domain\nvar x = \"column\"",
	}
	for sheet, want := range map[string]string{
		".save, .chosen, .plain, .btn.active, .big, .open, .bold, .late, .step-12 {}": "",
		".sm\\:flex {} .\\73 ave {} .field .error {} .lexxy-editor__content {}":       "",
		".button, .search,\n.row {}":                                               "unused-class 1 button, unused-class 1 search, unused-class 2 row",
		".commented {} .old {} .gone {} .bar {} .bundled {} .column {}":            "unused-class 1 commented, unused-class 1 old, unused-class 1 gone, unused-class 1 bar, unused-class 1 bundled, unused-class 1 column",
		"@media (min-width:.5em) { .save { &.nested {} .deep & { color: red } } }": "unused-class 1 nested, unused-class 1 deep",
		"@scope (.panel) to (.save) {} @supports selector(.no) { a {} }":           "unused-class 1 panel",
		"@keyframes x { 12.a% {} } a[href$=\".pdf\"], a[b=.c] {} /* .d {} */ a {}": "",
		"a { background: url(x.svg;y{.z) ; b: \"}.q{\" } .last {}":                 "unused-class 1 last",
		"é { } .x\u00e9 {}": "unused-class 1 x",
		"/* grail:ignore unused-class Why. */ .a { .b {} } .c {}":                    "unused-class 1 c",
		"/* grail:ignore unused-class */ @media print { .a {} } .c {}":               "unused-class 1 c",
		".a {}\n/* grail:ignore-file unused-class */ .b {} .c {}":                    "unused-class 1 a",
		"/* grail:ignore unset-variable */ .a {} /* grail:ignore unused */ .zeta {}": "unused-class 1 a, unused-class 1 zeta",
		"{ .a {} } } .zeta {": "unused-class 1 a, unused-class 1 zeta",
	} {
		if got := styleProblems(t, files, sheet); got != want {
			t.Errorf("%s\ngot  %s\nwant %s", sheet, got, want)
		}
	}
}

func TestUnsetVariable(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"show.html.grail": `<p style="--width: {{ data.Width }}; color: var(--read)">`,
		"page.js":         `el.style.setProperty("--top", y); getComputedStyle(el).getPropertyValue("--asked")`,
	}
	for sheet, want := range map[string]string{
		"@property --typed { syntax: '*' } a { --own: 1; b: var(--typed) var( --own ) var(--width) var(--top) }": "",
		"a { b: var(--read) var(--asked) }":                                                      "unset-variable 1 --read, unset-variable 1 --asked",
		"a { b: var(--x, 1px) var(--y,) var(--x, var(--z)) }":                                    "unset-variable 1 --z",
		"a { b: \"var(--x)\" /* var(--y) */ }\na { --c: VAR(--z) }":                              "unset-variable 2 --z",
		"a { /* grail:ignore unset-variable The page sets it. */\n b: var(--x);\n c: var(--y) }": "unset-variable 3 --y",
		"/* grail:ignore-file unset-variable */ a { b: var(--x) }":                               "",
		"a { b: var(": "",
	} {
		if got := styleProblems(t, files, sheet); got != want {
			t.Errorf("%s\ngot  %s\nwant %s", sheet, got, want)
		}
	}
}

func FuzzStyles(f *testing.F) {
	f.Add(".a { b: var(--c) }", `<p class="a {{ b }}">`, "el.className = `a`")
	f.Add("/* grail:ignore unused-class */ @media x { .\\61 {", "<a b='{% c", "'\\")
	f.Add("}{ url(", "<", "/*")
	f.Fuzz(func(t *testing.T, sheet, page, script string) {
		var s Styles
		s.Add("a.css", []byte(sheet))
		s.Add("a.html.grail", []byte(page))
		s.Add("a.js", []byte(script))
		for _, p := range s.Check([]byte(sheet)) {
			if p.Line < 1 || p.Column < 1 || p.Line > 1+strings.Count(sheet, "\n") {
				t.Fatal(p)
			}
		}
	})
}
