package richtext

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

// Include a following sibling so trimming the entire document cannot hide
// an extra or missing line break inside a block.
func TestPlainText(t *testing.T) {
	for _, tc := range []struct{ html, text string }{
		{"<p>One<br></p><div>Two<br></div>Three", "One\n\nTwo\nThree"},
		{"<div>one</div><div></div><div>two</div>", "one\n\ntwo"},
		{"a\n\n<b>b </b>c<br><em>d</em>", "ab c\nd"},
		{"<strong>a<br></strong>b", "a\nb"},
		{"<blockquote>   Hello <b>there</b>! </blockquote>Next", "   “Hello there!” \n\nNext"},
		{`<blockquote>Hi</blockquote><div><cite>Ada <a href="https://example.org/">#</a></cite></div><p>Thanks</p>`, "“Hi”\n\nAda #\nThanks"},
		{"<blockquote>  <br></blockquote>Next", "“”Next"},
		{"<blockquote>&nbsp;Hi&nbsp;</blockquote>", "“\u00a0Hi\u00a0”"},
		{"<figure><figcaption>Title<br></figcaption></figure>", "[Title]"},
		{"<li>a</li><li>b</li>", "• a\n• b"},
		{"<ol><li>one</li><p>aside</p><li>two</li></ol>end", "1. one\naside\n\n3. two\n\nend"},
		{"<ol>\n<!-- note -->here<li>one</li>\nthen<li>two</li></ol>", "\nhere1. one\n\nthen2. two"},
		{"<ol>\n<!-- note -->here<li>one</li>\n<!-- split -->then<li>two</li></ol>", "\nhere1. one\n\nthen2. two"},
		{"<ol><li>one</li><script>ignored</script><li>two</li></ol>", "1. one\n2. two"},
		{"<ol><div><span>prefix</span><li>one</li><li>two</li></div></ol>", "prefix2. one\n3. two"},
		{"<ul><li>A<ol><li>B<ul><li>C</li></ul></li><li>D</li></ol></li><li>E</li></ul>", "• A\n  1. B\n    • C\n  2. D\n• E"},
	} {
		doc, err := Parse(tc.html)
		if err != nil || doc.Text != tc.text {
			t.Errorf("%s: got %q, %v, want %q", tc.html, doc.Text, err, tc.text)
		}
	}
}

// Compare the same fragment conversion that Campfire's Message#plain_text_body
// uses for text without attachments. Grail gives table cells, pre and hr
// extra separators. Structural wrappers contribute their children only.
func TestRailsPlainText(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	inputs := []string{"", "Grailrender post 1", "茶 > 'quote'\n\n", "hello\nworld", "hello\rworld", "plain &amp; simple"}
	for _, tag := range strings.Fields("div p h1 h2 h3 h4 h5 h6 blockquote cite figcaption strong code") {
		for _, body := range []string{"", " ", "&nbsp;", "&nbsp;Hi&nbsp;", " 一<b>two</b> ", "a\n\n", "a<br><br>", "a&#13;&#10;<em>b<br></em>"} {
			inputs = append(inputs, fmt.Sprintf("before<br><%s>%s</%s>after", tag, body, tag))
		}
	}
	for _, tag := range strings.Fields("article aside footer header main nav section") {
		inputs = append(inputs, fmt.Sprintf("before<%s><p>one <strong>two</strong></p>three</%s>after", tag, tag))
	}
	for levels := 1; levels <= 4; levels++ {
		for mask := range 1 << levels {
			inner := ""
			for level := range levels {
				tag := []string{"ul", "ol"}[(mask>>level)&1]
				inner = fmt.Sprintf("<%s><li>one%s</li>\n<!-- note --><span>x</span><li>two</li></%s>", tag, inner, tag)
			}
			inputs = append(inputs, inner+"end")
		}
	}
	inputs = append(inputs, "<ol>"+strings.Repeat("<li>item</li>", 120)+"</ol>",
		`<blockquote><div><span>&lt;em&gt;Kevin&lt;/em&gt;</span> says <strong>hi</strong></div></blockquote><div><cite>Bea <a href="https://example.org/rooms/1/@1">#</a></cite></div><p>Thanks!</p>`,
		"<blockquote><div>first</div><blockquote> second </blockquote></blockquote>end",
		"<ol><li>outer</li><div><span>prefix</span><li>one</li><li>two</li></div></ol>",
		"<p>x</p><script>ignore()</script><style>ignore</style><p>y</p>")
	// Action Text trims the text nodes it receives. Compare the saved
	// fragment when filtering joins siblings or exposes nested list items.
	for _, raw := range []string{"Hel\n<script>removed</script>lo", "<ol>\n<!-- note -->here<li>one</li>\n<!-- split -->then<li>two</li></ol>", "<li><section><li>x</li>y"} {
		saved, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, string(saved.HTML))
	}
	data, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/activesupport/lib", "-I"+root+"/actiontext/lib",
		"-ractive_support", "-ractive_support/core_ext/object/blank", "-rjson", "-rnokogiri",
		"-raction_text/bottom_up_reducer", "-raction_text/plain_text_conversion", "-e",
		"puts JSON.generate(JSON.parse(STDIN.read).map { |s| ActionText::PlainTextConversion.node_to_plain_text(Nokogiri::HTML5.fragment(s)) })")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var want []string
	if err := json.Unmarshal(out, &want); err != nil || len(want) != len(inputs) {
		t.Fatalf("got %d Rails results for %d fragments: %v", len(want), len(inputs), err)
	}
	for i, source := range inputs {
		got, err := Parse(source)
		if err != nil || got.Text != want[i] {
			t.Errorf("%s: got %q, %v, Rails %q", source, got.Text, err, want[i])
		}
	}
}
