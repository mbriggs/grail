package webtest_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestUnexpectedResponse(t *testing.T) {
	long := strings.Repeat("é", 201)
	for _, tc := range []struct {
		headers map[string]string
		body    string
		want    string
		status  int
	}{
		{map[string]string{"Location": "/session/new?return_to=%2Fitems"}, "<a>moved</a>", ` (redirects to "/session/new?return_to=%2Fitems")`, 302},
		{map[string]string{"Location": "/items/1"}, "", "", 201},
		{map[string]string{"Allow": "GET, HEAD", "Content-Type": "text/plain"}, "Method Not Allowed", " (allows GET, HEAD)", 405},
		{map[string]string{"Content-Type": "text/plain; charset=utf-8"}, "Invalid edit version.\n", ` ("Invalid edit version.")`, 400},
		{map[string]string{"Content-Type": "text/plain"}, long, ` ("` + strings.Repeat("é", 200) + `...")`, 400},
		{map[string]string{"Content-Type": "text/plain"}, " \n", "", 400},
		{map[string]string{"Content-Type": "text/html"}, `<p>Reload</p><p role="status">Saved</p>`, "", 422},
		{map[string]string{"Content-Type": "text/html"}, `<ul role="alert"><li>Name is <b>required</b>.</li></ul><p role=alert> </p><template><p role=alert>Hidden</p></template>`, ` (alerts: "Name is required .")`, 422},
		{map[string]string{"Content-Type": "text/html"}, strings.Repeat("<p role=alert>Bad</p>", 5), ` (alerts: "Bad", "Bad", "Bad", ...)`, 422},
		{map[string]string{"Content-Type": "application/json"}, `{"secret":1}`, "", 422},
	} {
		h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			for name, value := range tc.headers {
				w.Header().Set(name, value)
			}
			w.WriteHeader(tc.status)
			testcases.WriteString(t, w, tc.body)
		})
		failure := &assertionFailure{TB: t}
		webtest.New(failure, h, "http://shop.example").Get("/items?page=2", 200)
		if want := fmt.Sprintf("GET /items?page=2 returned %d, want 200%s", tc.status, tc.want); failure.message != want {
			t.Errorf("got %q, want %q", failure.message, want)
		}
	}
}

// The response keeps one generic message. The test says which check refused it.
func TestRefusedForm(t *testing.T) {
	h := web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		testcases.WriteString(t, w, `<form><input type="hidden" name="authenticity_token" value="`+web.Token(r)+`"></form>`)
	}))
	for want, prepare := range map[string]func(*webtest.Session, *http.Request){
		"web: The browser didn't send a valid form cookie":           func(*webtest.Session, *http.Request) {},
		"web: This form has no token":                                func(s *webtest.Session, _ *http.Request) { s.Get("/", 200) },
		"web: This form's token doesn't match the browser's session": func(s *webtest.Session, r *http.Request) { s.Get("/", 200); r.Header.Set("X-CSRF-Token", "old") },
		"web: This form came from another address":                   func(_ *webtest.Session, r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		failure := &assertionFailure{TB: t}
		s := webtest.New(failure, h, "https://shop.example")
		r := webtest.Form(t, "POST", "/items", url.Values{"name": {"Tea"}})
		prepare(s, r)
		w := s.Do(r, 303)
		if failure.message != "POST /items returned 403, want 303: "+want {
			t.Error(failure.message)
		}
		if strings.Contains(w.Body.String(), strings.TrimPrefix(want, "web: ")) {
			t.Error("disclosed the reason", w.Body)
		}
	}
}

func TestAssertionValues(t *testing.T) {
	page := httptest.NewRecorder()
	page.Body.WriteString(`<p>Signed in as seller@example.org</p><form><input name="count" value="0"><input type="hidden" name="version" value="2"></form>`)
	for want, check := range map[string]func(testing.TB){
		`webtest: form control "count" is "0", want "12"`: func(tb testing.TB) { webtest.AssertValue(tb, page, "count", "12") },
		`webtest: control "version" is "2", want "1"`:     func(tb testing.TB) { webtest.AssertControlValue(tb, page, "version", "1") },
		`webtest: no complete text node in the HTML body matches "seller@example.org" (found "Signed in as seller@example.org")`: func(tb testing.TB) {
			webtest.AssertText(tb, page, "seller@example.org")
		},
		`webtest: no complete text node in the HTML body matches "Tea"`: func(tb testing.TB) { webtest.AssertText(tb, page, "Tea") },
	} {
		failure := &assertionFailure{TB: t}
		check(failure)
		if failure.message != want {
			t.Errorf("got %q, want %q", failure.message, want)
		}
	}
}
