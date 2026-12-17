package webtest_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSessions(t *testing.T) {
	h := web.Forms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "shop.example:8443" || r.TLS == nil || r.TLS.ServerName != "shop.example" || r.RequestURI != "/items?q=a%2Bb" || r.URL.Query().Get("q") != "a+b" {
			t.Fatal("wrong origin or query")
		}
		if r.Method == "GET" {
			fmt.Fprintf(w, `<script>var decoy='name="authenticity_token" value="bad"'</script>
   <form><input value="ignored" name="authenticity_token"><input value='%[1]s' name=authenticity_token TYPE=HIDDEN></form>
   <form><input type=hidden name=authenticity_token value='%[1]s'></form>`, web.Token(r))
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
		web.ResetCSRF(w, r)
		http.Redirect(w, r, "/done", 303)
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
	values.Set("authenticity_token", webtest.Token(t, alice.Get(path, 200)))
	req := webtest.Multipart(t, path, values, webtest.File{Field: "photos", Name: "one.png"}, webtest.File{Field: "photos", Name: "two.png", ContentType: "image/png", Data: []byte{0, 255}})
	alice.Do(req, 303)
	if req.MultipartForm == nil {
		t.Fatal("missing multipart form")
	}
}

func TestCookieScope(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/set" {
			http.SetCookie(w, &http.Cookie{Name: "a", Value: "one", Path: "/a"})
			http.SetCookie(w, &http.Cookie{Name: "b", Value: "two", Path: "/", Secure: true})
			return
		}
		for _, c := range r.Cookies() {
			fmt.Fprint(w, c.Value)
		}
	})
	for _, scheme := range []string{"http", "https"} {
		s := webtest.New(t, h, scheme+"://shop.example")
		s.Get("/set", 200)
		s.SetCookie(&http.Cookie{Name: "c", Value: "three", Path: "/"})
		req := httptest.NewRequest("PUT", "/a/1", strings.NewReader("body"))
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
