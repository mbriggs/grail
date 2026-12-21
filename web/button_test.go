package web_test

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/web"
)

const boostList view.Entry[web.FormHelpers, []string] = "boosts.html.grail"

func boostViews(t testing.TB, custom bool) *view.Snapshot {
	t.Helper()
	button := `{{ view.ButtonTo("Delete this boost", path, "DELETE") }}`
	if custom {
		button = `{% render "form", view.Submission(path, "DELETE") do %}<button class="boost-delete"><span aria-hidden="true">−</span><span>Delete this boost</span></button>{% end %}`
	}
	files := fstest.MapFS{
		"boosts.html.grail": {Data: []byte(`{% for path in data %}` + button + `{% end %}`)},
		"_form.html.grail":  {Data: []byte(`<form action="{{ data.Action }}" method="{{ data.Method }}">{{ data.Hidden }}{% yield %}</form>`)},
	}
	set, err := view.Load(files, boostList)
	if err != nil {
		t.Fatal(err)
	}
	return set.Snapshot()
}

func TestBoostButtons(t *testing.T) {
	for _, custom := range []bool{false, true} {
		snapshot := boostViews(t, custom)
		// #nosec G101 -- Literal punctuation tests attribute escaping.
		forms := web.FormHelpers{Token: `x"><img src=x>`}
		body, err := boostList.Render(snapshot, forms, []string{"/boosts/1", "/boosts/2"})
		if err != nil || strings.Contains(string(body), "<img") || strings.Count(string(body), "Delete this boost") != 2 {
			t.Fatal(body, err)
		}
		for _, target := range rejected {
			body, err := boostList.Render(snapshot, forms, []string{"/boosts/1", target})
			if err == nil || body != "" {
				t.Fatalf("target %q after valid button returned %q, %v", target, body, err)
			}
		}
	}
}

func BenchmarkBoostButtons(b *testing.B) {
	paths := make([]string, 50)
	for i := range paths {
		paths[i] = fmt.Sprintf("/rooms/1/messages/2/boosts/%d", i+1)
	}
	forms := web.FormHelpers{Token: strings.Repeat("x", 86)}
	for _, custom := range []bool{false, true} {
		snapshot := boostViews(b, custom)
		for _, n := range []int{1, len(paths)} {
			b.Run(fmt.Sprintf("custom=%t/%d", custom, n), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := boostList.Render(snapshot, forms, paths[:n]); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// Compare the fixed hidden inputs against the full contextual template,
// including quote, plus and NUL handling for nonstandard token sources.
func FuzzButtonEscaping(f *testing.F) {
	const ref = `<form action="{{.Action}}" method="post"><input type="hidden" name="authenticity_token" value="{{.Token}}"><input name="_method" type="hidden" value="DELETE"><button>{{.Label}}</button></form>`
	tpl := template.Must(template.New("reference").Parse(ref))
	f.Add("x+\x00&'\"", "/a?b=1&c=2", "</button>")
	f.Add("ok", "/a b", "Tea & toast")
	f.Fuzz(func(t *testing.T, token, target, text string) {
		if token == "" || !web.LocalPath(target) {
			return
		}
		got, err := (web.FormHelpers{Token: token}).ButtonTo(text, target, "DELETE")
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := tpl.Execute(&out, struct{ Action, Token, Label string }{target, token, text}); err != nil {
			t.Fatal(err)
		}
		if string(got) != out.String() {
			t.Fatalf("button %q, reference %q", got, out.String())
		}
	})
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserBoostButton(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	snapshot := boostViews(t, true)
	handler, err := web.TrustProxies(web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !web.IsHTTPS(r) || web.RemoteIP(r) != "192.0.2.10" {
			http.Error(w, "missing proxy", 500)
			return
		}
		if r.Method == "DELETE" {
			testcases.WriteString(t, w, r.RequestURI)
			return
		}
		forms := web.FormHelpers{Token: web.Token(r)}
		body, err := boostList.Render(snapshot, forms, r.URL.Query()["to"])
		if err != nil {
			http.Error(w, "invalid action", 400)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		testcases.WriteString(t, w, fmt.Sprint(body))
	})), "127.0.0.1/32")
	if err != nil {
		t.Fatal(err)
	}
	// The proxy advertises HTTPS. Serve the browser over TLS too so it can
	// return the Secure, host-only CSRF cookie on every engine.
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	args := []string{"testdata/button.mjs", server.URL}
	for _, target := range rejected {
		args = append(args, url.QueryEscape(target))
	}
	if out, err := testcases.Node(ctx, args...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
