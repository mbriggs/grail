package richtext

import (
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
		archived, err := policy.Import(source+slot, func(Attachment) (string, error) {
			t.Fatal("signed slot treated as unsigned")
			return "", nil
		})
		if err != nil || archived != want+slot {
			t.Fatal(policy, archived, err)
		}
		doc, err := policy.Scan(archived, func(s string) (string, error) { return s, nil })
		if err != nil {
			t.Fatal(err)
		}
		labels := map[string]string{"signed": "Ada"}
		stored, _, err := doc.Stored(labels, "guest", "@")
		if err != nil || stored != archived {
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
	for _, href := range []string{"/rooms/1/@4", "/%2Fexample.org", "/&#92;other", "mailto:a+b@example.org", "mailto:ab@example.org?bcc=x@y", "mailto:a%0ab@b", "java&#x73;cript:alert(1)"} {
		f.Add(href)
	}
	links := LinkPolicy{LocalPaths: true, Mailto: true}
	base := &url.URL{Scheme: "https", Host: "app.test", Path: "/rooms/1"}
	f.Fuzz(func(t *testing.T, href string) {
		if len(href) > 2048 || strings.Contains(href, `"`) {
			return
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
