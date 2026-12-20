package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
	"golang.org/x/net/html"
)

const label = `Save <img src=x> & "close"`
const action = "/products/7?a=1&b=2"

var verbs = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}

type buttonForm struct {
	action, method, label string
	values                url.Values
}

func parseButton(t *testing.T, markup string) buttonForm {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		t.Fatal(err)
	}
	f := buttonForm{values: url.Values{}}
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		a := map[string]string{}
		for _, attr := range n.Attr {
			a[attr.Key] = attr.Val
		}
		switch n.Data {
		case "html", "head", "body":
		case "form":
			if f.action != "" {
				t.Fatal("extra form")
			}
			f.action, f.method = a["action"], strings.ToUpper(a["method"])
		case "input":
			if n.Parent.Data != "form" || a["type"] != "hidden" {
				t.Fatal(markup)
			}
			value := a["value"]
			if a["name"] == "_method" {
				value = strings.ToUpper(value)
			}
			f.values.Add(a["name"], value)
		case "button":
			if n.Parent.Data != "form" || n.FirstChild == nil || n.FirstChild != n.LastChild || n.FirstChild.Type != html.TextNode || f.label != "" {
				t.Fatal(markup)
			}
			f.label = n.FirstChild.Data
		default:
			t.Fatal("unexpected element", n.Data)
		}
	}
	return f
}

func TestButtonTo(t *testing.T) {
	for _, method := range verbs {
		t.Run(method, func(t *testing.T) {
			handler := web.Forms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/" {
					form, err := (web.FormHelpers{Token: web.Token(r)}).ButtonTo(label, action, method)
					if err != nil {
						t.Fatal(err)
					}
					w.Write([]byte(form))
					return
				}
				if r.Method != method {
					t.Fatal(r.Method)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
			f := parseButton(t, w.Body.String())
			if f.action != action || f.label != label {
				t.Fatal(f)
			}
			if method == "GET" {
				if f.method != "GET" || len(f.values) != 0 {
					t.Fatal(f)
				}
			} else {
				if f.method != "POST" || len(f.values["authenticity_token"]) != 1 {
					t.Fatal(f)
				}
				overrides := f.values["_method"]
				if method == "POST" && len(overrides) != 0 || method != "POST" && (len(overrides) != 1 || overrides[0] != method) {
					t.Fatal(f)
				}
			}
			r := httptest.NewRequestWithContext(t.Context(), f.method, f.action, strings.NewReader(f.values.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.AddCookie(w.Result().Cookies()[0])
			w = httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != 204 {
				t.Fatal(w.Code)
			}
		})
	}
}

func TestStandaloneForms(t *testing.T) {
	var standalone web.FormHelpers
	for _, method := range verbs {
		body, err := standalone.ButtonTo(label, action, method)
		if (err == nil) != (method == "GET") || err != nil && body != "" {
			t.Fatal(method, body, err)
		}
	}
	forms := web.FormHelpers{Token: "private"}
	for _, target := range rejected {
		if body, err := forms.ButtonTo(label, target, "POST"); err == nil || body != "" {
			t.Fatal(target, body)
		}
	}
	for _, method := range []string{"", "OPTIONS", "get", "HEAD", "POST\n"} {
		if body, err := forms.ButtonTo(label, action, method); err == nil || body != "" {
			t.Fatal(method, body)
		}
	}
}

func TestRailsButtonTo(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "action_view"
ActionView::Helpers::NavigationHelper.button_to_generates_button_tag = true
ActionView::Helpers::FormTagHelper.default_enforce_utf8 = false
view = ActionView::Base.empty
def view.protect_against_forgery? = true
def view.embed_authenticity_token? = true
def view.request_forgery_protection_token = :authenticity_token
def view.form_authenticity_token(**) = "masked"
label, action, *methods = ARGV
print methods.map { |method| view.button_to(label, action, method: method) }.join("\0")
`
	args := []string{"-I" + root + "/actionview/lib", "-I" + root + "/activesupport/lib", "-I" + root + "/actionpack/lib", "-e", ruby, label, action}
	out, err := exec.CommandContext(t.Context(), "ruby", append(args, verbs...)...).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	all := strings.Split(string(out), "\x00")
	if len(all) != len(verbs) {
		t.Fatal(string(out))
	}
	for i, method := range verbs {
		body, err := (web.FormHelpers{Token: "masked"}).ButtonTo(label, action, method)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := parseButton(t, string(body)), parseButton(t, all[i]); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %#v, Rails %#v", method, got, want)
		}
	}
}
