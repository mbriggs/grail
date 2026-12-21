package webtest_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSessions(t *testing.T) {
	h := web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "shop.example:8443" || r.TLS == nil || r.TLS.ServerName != "shop.example" || r.RequestURI != "/items?q=a%2Bb" || r.URL.Query().Get("q") != "a+b" {
			t.Fatal("wrong origin or query")
		}
		if r.Method == "GET" {
			testcases.WriteString(t, w, fmt.Sprintf(`<script>var decoy='name="authenticity_token" value="bad"'</script>
   <form><input value="ignored" name="authenticity_token"><input value='%[1]s' name=authenticity_token TYPE=HIDDEN></form>
   <form><input type=hidden name=authenticity_token value='%[1]s'></form>`, web.Token(r)))
			return
		}
		if r.Method != "PATCH" || !slices.Equal(r.PostForm["active"], []string{"0", "1"}) {
			t.Fatal("lost method or repeated fields")
		}
		if form := r.MultipartForm; form != nil {
			files := form.File["photos"]
			if len(files) != 2 || files[0].Filename != "one.png" || files[1].Filename != "two.png" || files[1].Size != 2 {
				t.Fatal("lost repeated file parts")
			}
			if files[0].Header.Get("Content-Type") != "application/octet-stream" || files[1].Header.Get("Content-Type") != "image/png" {
				t.Fatal("lost default or explicit file type")
			}
		}
		if err := web.SessionCookie("session").Set(w, r, ""); err != nil {
			t.Fatal(err)
		}
		http.Redirect(w, r, "/done", http.StatusSeeOther)
	}))
	const origin = "https://shop.example:8443"
	const path = "/items?q=a%2Bb"
	alice, bob := webtest.New(t, h, origin), webtest.New(t, h, origin)
	form := alice.Get(path, 200)
	values := url.Values{"_method": {"PATCH"}, "active": {"0", "1"}}
	alice.Post(path, values, 403)
	values.Set("authenticity_token", webtest.Token(t, form))
	if form.Body.Len() == 0 {
		t.Fatal("token lookup consumed body")
	}
	bob.Get(path, 200)
	bob.Post(path, values, 403)
	alice.Get(path, 200)
	if alice.Post(path, values, 303).Header().Get("Location") != "/done" {
		t.Fatal("lost redirect")
	}
	alice.Post(path, values, 403)
	values.Set("authenticity_token", alice.GetToken(path))
	req := webtest.Multipart(t, path, values, webtest.File{Field: "photos", Name: "one.png"}, webtest.File{Field: "photos", Name: "two.png", ContentType: "image/png", Data: []byte{0, 255}})
	alice.Do(req, 303)
	if req.MultipartForm == nil {
		t.Fatal("missing multipart form")
	}
}

func TestMultipartTokenFirst(t *testing.T) {
	fields := url.Values{"article": {strings.Repeat("a", 64<<10)}, "authenticity_token": {"token"}}
	req := webtest.Multipart(t, "/", fields)
	reader, err := req.MultipartReader()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"authenticity_token", "article"} {
		part, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		if part.FormName() != name {
			t.Fatalf("got %q, want %q", part.FormName(), name)
		}
	}
}

func TestCookieScope(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/set" {
			// Only the second cookie should disappear over plain HTTP.
			w.Header().Add("Set-Cookie", "a=one; Path=/a; HttpOnly; SameSite=Lax")
			w.Header().Add("Set-Cookie", "b=two; Path=/; Secure; HttpOnly; SameSite=Lax")
			return
		}
		for _, c := range r.Cookies() {
			testcases.WriteString(t, w, c.Value)
		}
	})
	for _, scheme := range []string{"http", "https"} {
		s := webtest.New(t, h, scheme+"://shop.example")
		s.Get("/set", 200)
		shared, err := http.ParseSetCookie("c=three; Path=/; HttpOnly; SameSite=Lax")
		if err != nil {
			t.Fatal(err)
		}
		s.SetCookie(shared)
		req := httptest.NewRequestWithContext(t.Context(), "PUT", "/a/1", strings.NewReader("body"))
		want := "three"
		if scheme == "https" {
			want = "two" + want
		}
		if got := s.Do(req, 200).Body.String(); got != "one"+want {
			t.Fatalf("%s got %q", scheme, got)
		}
		if got := s.Get("/ab", 200).Body.String(); got != want {
			t.Fatalf("%s got %q", scheme, got)
		}
	}
}

type assertionFailure struct {
	testing.TB
	message string
}

func (f *assertionFailure) Fatalf(format string, args ...any) {
	f.message = fmt.Sprintf(format, args...)
}

func TestAssertRedirect(t *testing.T) {
	const target = "/session?next=%2Fprivate"
	for _, tc := range []struct {
		locations []string
		code      int
		ok        bool
	}{
		{code: 301, locations: []string{target}, ok: true},
		{code: 302, locations: []string{target}, ok: true},
		{code: 303, locations: []string{target}, ok: true},
		{code: 307, locations: []string{target}, ok: true},
		{code: 308, locations: []string{target}, ok: true},
		{code: 201, locations: []string{target}, ok: false},
		{code: 304, locations: []string{target}, ok: false},
		{code: 302, locations: nil, ok: false},
		{code: 302, locations: []string{target, target}, ok: false},
		{code: 302, locations: []string{"/session?next=/private"}, ok: false},
	} {
		w := httptest.NewRecorder()
		for _, location := range tc.locations {
			w.Header().Add("Location", location)
		}
		w.WriteHeader(tc.code)
		w.Header().Set("Location", target) // Too late to change the redirect.
		failure := &assertionFailure{TB: t}
		webtest.AssertRedirect(failure, w, target)
		if (failure.message == "") != tc.ok || strings.Contains(failure.message, "private") {
			t.Errorf("status %d, %d locations: %q", tc.code, len(tc.locations), failure.message)
		}
	}
}
