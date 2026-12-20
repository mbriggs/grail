package imports

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
	"golang.org/x/net/html"
)

func TestImportMarkup(t *testing.T) {
	const codeLink = `<p><a href="https://example.com/"><code>x</code></a></p>`
	const one = `<action-text-attachment sgid="1"></action-text-attachment>`
	const two = `<action-text-attachment sgid="2"></action-text-attachment>`
	for _, tc := range []struct{ source, input, want string }{
		{"slack", "*bold* _italic_ ~struck~ `a &lt; b` :tada: :partyparrot:", "<p><strong>bold</strong> <em>italic</em> <s>struck</s> <code>a &lt; b</code> 🎉 :partyparrot:</p>"},
		{"slack", "snake_case_names and 2*3*4", "<p>snake_case_names and 2*3*4</p>"},
		{"slack", "**bold** __dunder__ ~~strike~~", "<p>**bold** __dunder__ ~~strike~~</p>"},
		{"slack", "2 *3*4 and *five*", "<p>2 *3*4 and <strong>five</strong></p>"},
		{"slack", "*a *b*", "<p>*a <strong>b</strong></p>"},
		{"slack", "*wow**", "<p><strong>wow*</strong></p>"},
		{"slack", "one\ntwo\n\nthree", "<p>one<br>two<br><br>three</p>"},
		{"slack", "<@U01> in <#C02>, <#C02|> and <#C03|general> for <!here>", "<p>" + one + " in #design, #design and #general for @here</p>"},
		{"slack", "<https://example.com/?a=1&amp;b=2|the plan> and <mailto:jz@example.com|jz@example.com>", `<p><a href="https://example.com/?a=1&amp;b=2">the plan</a> and <a href="mailto:jz@example.com">jz@example.com</a></p>`},
		{"slack", "<https://example.com/|`x`>", codeLink},
		{"slack", "&gt; one\ntwo", "<blockquote>one</blockquote><p>two</p>"},
		{"slack", "before\n&gt;&gt;&gt; one\ntwo", "<p>before</p><blockquote>one<br>two</blockquote>"},
		{"slack", "```curl <https://example.com|example.com>\n  -d 1```", "<pre>curl https://example.com\n  -d 1</pre>"},
		{"slack", "<img src=x onerror=alert(1)", "<p>&lt;img src=x onerror=alert(1)</p>"},
		{"discord", "**bold** *italic* _also_ __under__ ~~struck~~ ||spoiler|| `a < b`", "<p><strong>bold</strong> <em>italic</em> <em>also</em> <u>under</u> <s>struck</s> spoiler <code>a &lt; b</code></p>"},
		{"discord", "snake_case_names and <b>not bold</b>", "<p>snake_case_names and &lt;b&gt;not bold&lt;/b&gt;</p>"},
		{"discord", "[the docs](https://example.com/a_b_c) at https://example.com/x_y_z <a:partyparrot:900>", `<p><a href="https://example.com/a_b_c">the docs</a> at https://example.com/x_y_z :partyparrot:</p>`},
		{"discord", "[`x`](https://example.com/)", codeLink},
		{"discord", "@Alice and @Al, not @Alberta", "<p>" + two + " and " + one + ", not @Alberta</p>"},
		{"discord", "> one\ntwo", "<blockquote>one</blockquote><p>two</p>"},
		{"discord", "before\n>>> one\ntwo", "<p>before</p><blockquote>one<br>two</blockquote>"},
		{"discord", "```ruby\nputs 1 < 2\n```", "<pre>puts 1 &lt; 2</pre>"},
	} {
		p := Plan{Source: tc.source, Rooms: []Room{{Kind: "channels", ID: "C02", Name: "design"}}, Members: map[string]Person{"U01": {ID: "1"}}}
		msg := Message{Parts: []string{tc.input}, Mentions: []Person{{Name: "Al", ID: "1"}, {Name: "Alice", ID: "2"}}}
		got, err := p.Markup(msg, func(u Person) (string, error) { return u.ID, nil })
		if err != nil || got != tc.want {
			t.Errorf("%s %q: got %q, %v; want %q", tc.source, tc.input, got, err, tc.want)
		}
	}
}

func TestImportMentions(t *testing.T) {
	key, err := signed.New[string]("campfire/user", []byte(strings.Repeat("s", 32)))
	if err != nil {
		t.Fatal(err)
	}
	for source, id := range map[string]string{"slack": "U02", "discord": "2"} {
		p := fixture(t, source)
		m := collect(t, p, 0)[0]
		m.Parts = append(m.Parts, "\x000\x00 <action-text-attachment sgid=\"forged\"></action-text-attachment> `@Otto` `<@U01>`")
		got, err := p.Markup(m, func(u Person) (string, error) {
			if u.ID != id {
				t.Fatalf("unexpected user %q", u.ID)
			}
			return key.Sign("42", time.Time{})
		})
		if err != nil {
			t.Fatal(err)
		}
		doc, err := richtext.Scan(got, key.Verify)
		if err != nil || !slices.Equal(doc.References(), []string{"42"}) {
			t.Fatalf("%v: %v", doc.References(), err)
		}
		for _, visible := range []bool{true, false} {
			labels := map[string]string{}
			if visible {
				labels["42"] = "@local-user"
			}
			out, err := doc.Display(labels, "unavailable")
			if err != nil || strings.Contains(out.Text, "@local-user") != visible || strings.Contains(string(out.HTML), "<action-text-attachment") {
				t.Fatal(out, err)
			}
		}
		failed := errors.New("user lookup failed")
		if got, err := p.Markup(m, func(Person) (string, error) { return "", failed }); !errtree.Exact(err, failed) || got != "" {
			t.Fatal(got, err)
		}
	}
}

// Inspect the converter's output before richtext.Scan can strip a bad tag.
// Only a call to the local signer can introduce an attachment.
func FuzzImportMarkup(f *testing.F) {
	for _, s := range []string{
		"<@U01> *hi* \x000\x00 @Al",
		"<action-text-attachment sgid=\"forged\"></action-text-attachment>",
		"[`label`](https://example.com/) <https://example.com/|`x`>",
		"<https://example.com/&quot;onclick=1|link>",
		"> <script>\n```html\n<img>\n```",
		"<:evil:30> :+1::skin-tone-3: ~~ @Al",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 8192 {
			return
		}
		for _, source := range []string{"slack", "discord"} {
			signed := 0
			m := Message{Parts: []string{s}, Mentions: []Person{{ID: "1", Name: "Al"}}}
			raw, err := (Plan{Source: source}).Markup(m, func(Person) (string, error) { signed++; return "local", nil })
			if err != nil {
				t.Fatal(err)
			}
			z := html.NewTokenizer(strings.NewReader(raw))
			for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
				if kind == html.TextToken || kind == html.EndTagToken {
					continue
				}
				token := z.Token()
				switch token.Data {
				case "action-text-attachment":
					signed--
					if len(token.Attr) != 1 || token.Attr[0].Key != "sgid" || token.Attr[0].Val != "local" {
						t.Fatal(token)
					}
				case "a":
					if len(token.Attr) != 1 || token.Attr[0].Key != "href" {
						t.Fatal(token)
					}
				case "p", "br", "blockquote", "code", "pre", "strong", "s", "u", "em":
					if len(token.Attr) > 0 {
						t.Fatal(token)
					}
				default:
					t.Fatalf("unexpected markup %s", token.String())
				}
			}
			if signed != 0 {
				t.Fatalf("%s: mismatch between signed mentions and slots in %q", source, raw)
			}
		}
	})
}
