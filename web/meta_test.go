package web_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
	"golang.org/x/net/html"
)

type documentTokens struct{ Token, Nonce string }

var metaPage = testView[documentTokens](`<!doctype html><html><head>{% if data.Token != "" %}<meta name="csrf-param" content="authenticity_token">
<meta name="csrf-token" content="{{ data.Token }}">{% end %}{% if data.Nonce != "" %}<meta name="csp-nonce" content="{{ data.Nonce }}">{% end %}</head><body></body></html>`)

func metaValues(t *testing.T, markup string) [][2]string {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		t.Fatal(err)
	}
	var tags [][2]string
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode {
			continue
		}
		switch node.Data {
		case "html", "head", "body":
		case "meta":
			if node.Parent.Data != "head" || len(node.Attr) != 2 {
				t.Fatal(markup)
			}
			var pair [2]string
			for _, a := range node.Attr {
				switch a.Key {
				case "name":
					pair[0] = a.Val
				case "content":
					pair[1] = a.Val
				default:
					t.Fatal(a)
				}
			}
			tags = append(tags, pair)
		default:
			t.Fatal(node.Data)
		}
	}
	return tags
}

func renderedMeta(t *testing.T, data documentTokens) [][2]string {
	t.Helper()
	var out strings.Builder
	if err := metaPage(&out, data); err != nil {
		t.Fatal(err)
	}
	return metaValues(t, out.String())
}

func TestDocumentMetadata(t *testing.T) {
	// #nosec G101 -- The fixture checks the rendered meta attribute.
	const token = `x"><script>bad()</script>&`
	const nonce = "iyhD0Yc0W+c="
	for _, data := range []documentTokens{{}, {Token: token}, {Nonce: nonce}, {token, nonce}} {
		var want [][2]string
		if data.Token != "" {
			want = append(want, [2]string{"csrf-param", "authenticity_token"}, [2]string{"csrf-token", token})
		}
		if data.Nonce != "" {
			want = append(want, [2]string{"csp-nonce", nonce})
		}
		if got := renderedMeta(t, data); !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestRailsDocumentMetadata(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "action_view"
require "json"
v = ActionView::Base.empty
class << v
  attr_accessor :protect, :embed, :policy
  def protect_against_forgery? = protect
  def embed_authenticity_token? = embed
  def request_forgery_protection_token = :authenticity_token
  def form_authenticity_token = "masked"
  def content_security_policy? = policy
  def content_security_policy_nonce = "iyhD0Yc0W+c="
end
puts JSON.generate((0...8).map do |mask|
  v.protect, v.embed, v.policy = mask[0] == 1, mask[1] == 1, mask[2] == 1
  [v.csrf_meta_tags, v.csp_meta_tag].join
end)
`
	out, err := testcases.Ruby(t.Context(), "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-e", ruby).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var fixtures []string
	if err := json.Unmarshal(out, &fixtures); err != nil || len(fixtures) != 8 {
		t.Fatal(err, string(out))
	}
	for mask, markup := range fixtures {
		var data documentTokens
		if mask&3 == 3 {
			data.Token = "masked"
		}
		if mask&4 != 0 {
			data.Nonce = "iyhD0Yc0W+c="
		}
		if got, want := renderedMeta(t, data), metaValues(t, markup); !slices.Equal(got, want) {
			t.Fatalf("mask %d got %v, Rails %v", mask, got, want)
		}
	}
}

func TestBrowserDocumentMetadata(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	app := httptest.NewServer(web.Forms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		data := documentTokens{web.Token(r), rand.Text()}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Security-Policy", "script-src 'nonce-"+data.Nonce+"'")
		if err := metaPage(w, data); err != nil {
			t.Error(err)
		}
	})))
	defer app.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if out, err := testcases.Node(ctx, "testdata/metadata.mjs", app.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
