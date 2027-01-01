package richtext

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const letter = Bold | Italic | Links | Attachments

func TestPolicyClean(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		policy       Policy
		source, want string
		removed      Formats
	}{
		"nothing but paragraphs":  {Policy{}, "<p>One <strong>two</strong><br>three</p>", "<p>One two<br>three</p>", Bold},
		"plain text":              {Policy{}, "One & two", "One &amp; two", 0},
		"everything":              {Policy{Formats: AllFormats}, `<h2>A</h2><ul><li>b</li></ul><hr>`, "<h2>A</h2><ul><li>b</li></ul><hr>", 0},
		"headings":                {Policy{}, "<h1>One</h1><h2>Two</h2>", "<p>One</p><p>Two</p>", Headings},
		"a list":                  {Policy{}, "<ul><li>One</li><li>Two<ol><li>Three</li></ol></li></ul>", "<p>One</p><p>Two</p><p>Three</p>", Lists},
		"a heading in a list":     {Policy{Formats: Lists}, "<ul><li><h2>One</h2></li></ul>", "<ul><li><p>One</p></li></ul>", Headings},
		"a table":                 {Policy{}, "<table><tbody><tr><td>A</td><td><p>B</p></td></tr></tbody></table>", "<p>A</p><p>B</p>", Tables},
		"code":                    {Policy{}, "<pre data-language=\"go\">a\nb</pre><p>x <code>y</code></p>", "<p>a<br>b</p><p>x y</p>", Code},
		"a quote":                 {Policy{}, "<blockquote>One<p>Two</p></blockquote>", "<p>One</p><p>Two</p>", Quotes},
		"a divider":               {Policy{}, "<p>One</p><hr><p>Two</p>", "<p>One</p><p>Two</p>", Dividers},
		"small ones":              {Policy{}, "<p><u>a</u><s>b</s><mark>c</mark><sub>d</sub></p>", "<p>abcd</p>", Underline | Strike | Highlight | SubSup},
		"bold in a heading":       {Policy{Formats: Bold}, "<h1>One <b>two</b></h1>", "<p>One <b>two</b></p>", Headings},
		"blocks in bold":          {Policy{Formats: Bold}, "<b><h1>One</h1>two</b>", "<b><p>One</p>two</b>", Headings},
		"links off":               {Policy{}, `<p><a href="https://a.example">One</a></p>`, "<p>One</p>", Links},
		"a script link":           {Policy{Formats: Bold | Links}, `<p><a href="javascript:alert(1)"><b>One</b></a></p>`, "<p><b>One</b></p>", Links},
		"a relative link":         {Policy{Formats: Links}, `<p><a href="/one">One</a></p>`, "<p>One</p>", Links},
		"an allowed path":         {Policy{Formats: Links, Links: LinkPolicy{LocalPaths: true}}, `<p><a href="/one" class="x" target="_blank">One</a></p>`, `<p><a href="/one">One</a></p>`, 0},
		"an anchor":               {Policy{Formats: Links}, `<p><a name="x">One</a></p>`, "<p>One</p>", 0},
		"wrappers":                {Policy{}, `<section>One</section><section><span style="color:red">Two</span></section>`, "<p>One</p><p>Two</p>", 0},
		"a caption":               {Policy{}, "<figure><figcaption>One</figcaption></figure>", "<p>One</p>", 0},
		"empty formats":           {Policy{}, `<p><strong></strong><br></p><h1> </h1><a href="javascript:x"></a>`, "<p><br></p>", 0},
		"a place, links off":      {Policy{}, `<p><a name="x">One</a></p>`, "<p>One</p>", 0},
		"a quoted divider":        {Policy{Formats: Dividers}, "<blockquote><hr></blockquote>", "<hr>", Quotes},
		"a heading of nothing":    {Policy{}, `<h1><a href="https://a.example"><img src="x"></a></h1><h2>One</h2>`, "<p>One</p>", Headings | Links | Other},
		"a lone attachment":       {Policy{}, `<h1><action-text-attachment sgid="12"></action-text-attachment></h1>`, "", Headings | Attachments},
		"a hidden divider":        {Policy{}, "<x-box><hr></x-box>", "", Other},
		"a script":                {Policy{}, "<p>One</p><script>two</script><style>three</style>", "<p>One</p>", 0},
		"a picture":               {Policy{Formats: AllFormats}, `<p>One<img src="https://a.example/x.png"></p>`, "<p>One</p>", Other},
		"a drawing":               {Policy{Formats: AllFormats}, `<p>One<svg><style><img src=x onerror=y></style></svg></p>`, "<p>One</p>", Other},
		"an unknown element":      {Policy{Formats: AllFormats}, "<p>One<marquee>two</marquee></p>", "<p>One</p>", Other},
		"Word's empty element":    {Policy{}, "<p>One<o:p></o:p></p>", "<p>One</p>", 0},
		"an attachment":           {Policy{Formats: letter}, `<p>One <action-text-attachment sgid="12">x</action-text-attachment></p>`, "<p>One </p>", Attachments},
		"a remote picture":        {Policy{Formats: letter}, `<p><action-text-attachment url="https://a.example/x.png"></action-text-attachment></p>`, "<p></p>", Attachments},
		"an old Trix attachment":  {Policy{}, `<figure data-trix-attachment='{"sgid":"12"}'>x</figure><p>One</p>`, "<p>One</p>", Attachments},
		"space between two words": {Policy{}, "<p><b>One</b> <i>two</i></p>", "<p>One two</p>", Bold | Italic},
	} {
		got, removed, err := tt.policy.Clean(tt.source)
		if err != nil || string(got.HTML) != tt.want || removed != tt.removed {
			t.Errorf("%s: %s\nwant %s\nremoved %q, want %q, %v", name, got.HTML, tt.want, removed, tt.removed, err)
		}
	}
	for _, p := range []Policy{{Formats: Other}, {Formats: plain}, {Formats: Bold, Links: LinkPolicy{Mailto: true}}} {
		if _, _, err := p.Clean("x"); err == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	if got := (Headings | Tables | Links).String(); got != "links, headings and tables" || Bold.String() != "bold" || Formats(0).String() != "" {
		t.Error(got)
	}
	if got, _, _ := (Policy{}).Clean("<h1>One</h1><ul><li>Two</li><li>Three</li></ul>"); got.Text != "One\n\nTwo\n\nThree" {
		t.Errorf("searches %q", got.Text)
	}
}

func TestPolicyScan(t *testing.T) {
	t.Parallel()
	const attached = `<action-text-attachment sgid="%"></action-text-attachment>`
	tag := func(token string) string { return strings.Replace(attached, "%", token, 1) }
	var asked []string
	verify := func(token string) (string, bool, error) {
		asked = append(asked, token)
		if token == "away" {
			return "", false, context.DeadlineExceeded
		}
		return "photo " + token, token != "13", nil
	}
	p := Policy{Formats: letter}
	source := "<h1>Hi</h1><p>" + tag("12") + tag("13") + tag("12") + tag("") + " and " + tag("14") + "</p>"
	doc, removed, err := p.Scan(source, verify)
	if err != nil || removed != Headings|Attachments || !slices.Equal(doc.References(), []string{"photo 12", "photo 12", "photo 14"}) || !slices.Equal(asked, []string{"12", "13", "14"}) {
		t.Fatal(doc.References(), removed, asked, err)
	}
	labels := map[string]string{"photo 12": "a moth", "photo 14": "a beetle"}
	if shown, displayErr := doc.Display(labels, "gone"); displayErr != nil || shown.HTML != "<p>Hi</p><p>a motha moth and a beetle</p>" {
		t.Error(shown.HTML, displayErr)
	}
	// What's stored comes back the same, and loses nothing the next time.
	stored, _, err := doc.Stored(labels, "", "")
	if err != nil {
		t.Fatal(err)
	}
	again, removed, err := p.Scan(stored, verify)
	if err != nil || removed != 0 || !slices.Equal(again.References(), doc.References()) {
		t.Error(stored, removed, again.References(), err)
	}
	if _, _, err := p.Scan(tag("away"), verify); !errors.Is(err, context.DeadlineExceeded) {
		t.Error("a failed lookup looks like a refusal:", err)
	}
	if doc, removed, err := (Policy{Formats: Bold}).Scan("<p>One"+tag("12")+"</p>", nil); err == nil {
		t.Error("accepted no verifier", doc, removed)
	}
	asked = nil
	if doc, removed, err := (Policy{Formats: Bold}).Scan("<p>One"+tag("12")+"</p>", verify); err != nil || removed != Attachments || len(doc.References())+len(asked) != 0 {
		t.Error(doc.References(), removed, asked, err)
	}
}

// The samples are what Lexxy 1.0.4 wrote in Chromium and WebKit.
func TestPolicyLexxy(t *testing.T) {
	t.Parallel()
	samples := os.DirFS("testdata/lexxy")
	files, err := fs.Glob(samples, "*.html")
	if err != nil || len(files) != 8 {
		t.Fatal(files, err)
	}
	for _, name := range files {
		data, err := fs.ReadFile(samples, name)
		if err != nil {
			t.Fatal(err)
		}
		doc, removed, err := Policy{Formats: letter}.Scan(string(data), func(token string) (string, bool, error) { return token, true, nil })
		if err != nil {
			t.Fatal(name, err)
		}
		shown, err := doc.Display(map[string]string{"12": "[12]", "13": "[13]", "14": "[14]"}, "")
		if err != nil {
			t.Fatal(name, err)
		}
		want, photos, keeps := Formats(0), 2, "<strong>found</strong> a <em>moth</em>"
		switch {
		case strings.HasPrefix(name, "pasted"):
			want, photos, keeps = Lists|Quotes|Underline|Strike|Tables|Links, 0, "marked <strong>bold link</strong>"
		case strings.HasPrefix(name, "formats"):
			want, keeps = Headings|Highlight|SubSup|Dividers|Code, "<p>Look at [12] and [13] here.</p>"
		case strings.HasPrefix(name, "allowed-typed"):
			photos = 3
		}
		if all, lost, err := (Policy{Formats: AllFormats, Links: LinkPolicy{LocalPaths: true}}).Scan(string(data), func(token string) (string, bool, error) { return token, true, nil }); err != nil || lost != 0 {
			t.Errorf("%s: a policy for everything removed %q from %v, %v", name, lost, all, err)
		}
		if removed != want || len(doc.References()) != photos || !strings.Contains(string(shown.HTML), keeps) {
			t.Errorf("%s: removed %q, want %q, %d photos\n%s", name, removed, want, len(doc.References()), shown.HTML)
		}
	}
}

// Whatever the policy, cleaned text is safe, has only what's allowed, stays as it is the next
// time, and has every word that a policy for everything keeps.
func FuzzPolicy(f *testing.F) {
	samples := os.DirFS("testdata")
	for _, pattern := range []string{"lexxy/*.html", "mxss/*.html"} {
		files, _ := fs.Glob(samples, pattern)
		for _, path := range files {
			if data, err := fs.ReadFile(samples, path); err == nil {
				f.Add(string(data), uint32(letter))
				f.Add(string(data), uint32(0))
			}
		}
	}
	f.Add("<b><ul><li>a<table><tr><td>b<h1>c</h1></table></ul></b><a href=/x><a href=/y>z", uint32(Lists|Links))
	f.Fuzz(func(t *testing.T, source string, bits uint32) {
		if len(source) > 16<<10 {
			return
		}
		p := Policy{Formats: Formats(bits) & AllFormats}
		got, removed, err := p.Clean(source)
		if err != nil {
			return // Too deep, or a tree that doesn't settle.
		}
		assertSafeFragment(t, string(got.HTML))
		again, more, err := p.Clean(string(got.HTML))
		if err != nil || again != got || more != 0 {
			t.Fatalf("%q became %q and removed %q, %v", got.HTML, again.HTML, more, err)
		}
		nodes, err := html.ParseFragment(strings.NewReader(string(got.HTML)), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
		if err != nil {
			t.Fatal(err)
		}
		parent := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
		for _, n := range nodes {
			parent.AppendChild(n)
		}
		for n := range parent.Descendants() {
			if format := elements[n.Data]; n.Type == html.ElementNode && format != 0 && !p.Formats.Has(format) {
				t.Fatalf("%q has %s", got.HTML, n.Data)
			}
		}
		all, _, err := Policy{Formats: AllFormats}.Clean(source)
		if err != nil {
			return
		}
		if a, b := words(t, string(got.HTML)), words(t, string(all.HTML)); a != b {
			t.Fatalf("lost words: %q, want %q, from %q (reported %q)", a, b, source, removed)
		}
	})
}

// words is every character that isn't a space.
func words(t *testing.T, markup string) string {
	t.Helper()
	nodes, err := html.ParseFragment(strings.NewReader(markup), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	var add func(n *html.Node)
	add = func(n *html.Node) {
		if n.Type == html.TextNode {
			out.WriteString(n.Data)
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			add(child)
		}
	}
	for _, n := range nodes {
		add(n)
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, out.String())
}
