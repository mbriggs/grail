package richtext

import (
	"html/template"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestLinkPolicy(t *testing.T) {
	const local = `<a href="/rooms/1/@4">#</a>`
	const email = `<a href="mailto:person+work@example.org">mail</a>`
	const remote = `<a href="https://example.org/">site</a>`
	const slot = `<action-text-attachment sgid="signed"></action-text-attachment>`
	links := LinkPolicy{LocalPaths: true, Mailto: true}
	for policy, want := range map[LinkPolicy]string{
		{}:                 "<a>#</a><a>mail</a>",
		{LocalPaths: true}: local + "<a>mail</a>",
		{Mailto: true}:     "<a>#</a>" + email,
		links:              local + email,
	} {
		source := local + email + remote
		want += remote
		plain, err := policy.Parse(source)
		if err != nil || string(plain.HTML) != want {
			t.Fatal(policy, plain, err)
		}
		doc, err := policy.Scan(source+slot, func(s string) (string, error) { return s, nil })
		if err != nil {
			t.Fatal(err)
		}
		labels := map[string]string{"signed": "Ada"}
		stored, _, err := doc.Stored(labels, "guest", "@")
		if err != nil || stored != want+slot {
			t.Fatal(policy, stored, err)
		}
		for _, render := range []func(map[string]string, string) (Content, error){doc.Display, doc.Editor} {
			c, err := render(labels, "guest")
			if err != nil || !strings.HasPrefix(string(c.HTML), want) || !strings.Contains(c.Text, "Ada") {
				t.Fatal(policy, c, err)
			}
		}
	}
	for _, target := range []string{
		"//other.example", "/%2Fother.example", "/&#92;other.example", "/%00", "/x/../y",
		"java&#x73;cript:alert(1)", "data:text/html,x", "https://name@site.example/",
		"mailto:", "mailto:invalid", "mailto://x@y", "mailto:a@b,c@d", "mailto:a@b?bcc=c@d",
		"mailto:a@b#x", "mailto:a%0D%0Abcc@b", "mailto:a&#10;@b",
	} {
		got, err := links.Parse(`<a href="` + target + `">click</a>`)
		if err != nil || got.HTML != "<a>click</a>" {
			t.Errorf("%q: %s (%v)", target, got.HTML, err)
		}
	}
}

func FuzzLinkPolicy(f *testing.F) {
	for _, href := range []string{"o'brien@example.org", "https://example.org/a(b)?c=3&d=4.", "/rooms/1/@4", "/%2Fexample.org", "/&#92;other", "mailto:a+b@example.org", "mailto:ab@example.org?bcc=x@y", "mailto:a%0ab@b", "java&#x73;cript:alert(1)"} {
		f.Add(href)
	}
	links := LinkPolicy{LocalPaths: true, Mailto: true}
	base := &url.URL{Scheme: "https", Host: "app.test", Path: "/rooms/1"}
	f.Fuzz(func(t *testing.T, href string) {
		if len(href) > 2048 || strings.Contains(href, `"`) {
			return
		}
		// #nosec G203 -- The input for this linking check is a fully escaped text node.
		plain := template.HTML(html.EscapeString(href))
		linked := links.AutoLink(plain)
		if links.AutoLink(linked) != linked {
			t.Fatal("linked twice", linked)
		}
		// Leave entities intact so the HTML tokenizer decodes them before policy checks.
		input := `<a href="` + href + `">go</a>`
		safe, err := links.Parse(input)
		if err != nil {
			return
		}
		standard, err := Parse(input)
		if err != nil || safe == standard {
			return
		}
		z := html.NewTokenizer(strings.NewReader(string(safe.HTML)))
		if z.Next() != html.StartTagToken {
			t.Fatal(safe.HTML)
		}
		a := z.Token()
		if len(a.Attr) != 1 || a.Attr[0].Key != "href" {
			t.Fatal(a)
		}
		target := a.Attr[0].Val
		ref, err := url.Parse(target)
		if err != nil {
			t.Fatal(target, err)
		}
		if ref.Scheme == "mailto" {
			if ref.Opaque == "" || strings.ContainsAny(target, "%?#,\\\r\n") || strings.Count(target, "@") != 1 {
				t.Fatal(target)
			}
		} else if dest := base.ResolveReference(ref); !strings.HasPrefix(target, "/") || dest.Scheme != base.Scheme || dest.Host != base.Host || strings.ContainsAny(ref.Path, "\\\r\n") || strings.HasPrefix(ref.Path, "//") {
			t.Fatal(target)
		}
	})
}

func TestAutoLink(t *testing.T) {
	const anchor = `<a href="https://example.com">https://example.org</a>`
	const attr = `<span title="a> me@example.org <em>b</em>">c</span>`
	const input = anchor + attr + "<p>\n\nSee https://example.org/a?b=1&amp;c=2, or write to o'brien@example.org.</p>" +
		` (www.example.org/a(b)). &lt;img onerror=x&gt; https://user@example.org xhttps://bad.example`
	p := LinkPolicy{Mailto: true}
	got := p.AutoLink(input)
	for _, want := range []string{anchor + attr + "<p>\n\nSee ", `href="https://example.org/a?b=1&amp;c=2"`, `href="mailto:o%27brien@example.org"`, `>o&#39;brien@example.org</a>.</p>`, `href="http://www.example.org/a(b)"`, `</a>). &lt;img onerror=x&gt;`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Count(string(got), "<a ") != 4 || strings.Count(string(got), `target="_blank"`) != 3 || p.AutoLink(got) != got {
		t.Fatal(got)
	}
	for _, text := range []template.HTML{"https&#58;//example", "WWW.example", "me&#64;example&#46;org"} {
		if got := p.AutoLink(text); !strings.Contains(string(got), "<a ") {
			t.Errorf("missed %s", text)
		}
	}
	for _, text := range []template.HTML{"0@0.0&#39;@0.0", "ada@example.org+work@example.org", "ada@example.org_b@example.org"} {
		if got := p.AutoLink(text); got != text {
			t.Errorf("linked part of a malformed address %q as %s", text, got)
		}
	}
	if got := (LinkPolicy{}).AutoLink("me@example.org"); got != "me@example.org" {
		t.Fatal(got)
	}
}

func TestAutoLinkSkipsCodeAndPre(t *testing.T) {
	const literal = `<code>www.example.org</code><pre><strong>person@example.org</strong> https://example.org</pre>`
	const prose = `<p>https://example.org</p>`
	const linked = `<p><a href="https://example.org" target="_blank" rel="noopener noreferrer">https://example.org</a></p>`
	p := LinkPolicy{Mailto: true}
	if got := p.AutoLink(literal + prose); got != literal+linked {
		t.Fatalf("AutoLink = %s", got)
	}
}
