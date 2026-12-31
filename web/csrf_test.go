package web_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

func TestMaskedSessionToken(t *testing.T) {
	h := web.FormProtection{SessionCookie: "session"}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			testcases.WriteString(t, w, web.Token(r))
			return
		}
		if r.Header.Get("Content-Type") == "application/json" {
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != `{"_method":"DELETE"}` {
				t.Fatal(string(body), err)
			}
		}
		w.Header().Set("Method", r.Method)
		w.WriteHeader(204)
	}))
	send := func(r *http.Request, c *http.Cookie, session string, status int) *httptest.ResponseRecorder {
		t.Helper()
		if c != nil {
			r.AddCookie(c)
		}
		if session != "" {
			// #nosec G124 -- Request pairs have no response attributes.
			r.AddCookie(&http.Cookie{Name: "session", Value: session})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s got %d want %d: %s", r.Method, w.Code, status, w.Body)
		}
		return w
	}
	first := send(httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), nil, "a", 200)
	cookie := first.Result().Cookies()[0]
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Fatal("external navigation would replace the form secret")
	}
	token := first.Body.String()
	second := send(httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), cookie, "a", 200)
	if token == "" || token == cookie.Value || second.Body.String() == token || len(second.Result().Cookies()) != 0 {
		t.Fatal("expected new mask over stable cookie")
	}
	for _, test := range []struct {
		value, session, site string
		status               int
	}{
		{token, "a", "same-origin", 204}, {second.Body.String(), "a", "", 204},
		{token, "b", "", 403}, {token, "", "", 403}, {cookie.Value, "a", "", 403},
		{token, "a", "cross-site", 403}, {"", "a", "same-origin", 403},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(`{"_method":"DELETE"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", test.value)
		r.Header.Set("Sec-Fetch-Site", test.site)
		w := send(r, cookie, test.session, test.status)
		if test.status == 204 && w.Header().Get("Method") != "POST" {
			t.Fatal("JSON interpreted as method override")
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/?authenticity_token="+token, nil)
	send(r, cookie, "a", 403)
	r = httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
	r.Header.Set("Origin", "https://different.example")
	r.Header.Set("X-CSRF-Token", token)
	send(r, cookie, "a", 403)
	preflight := send(httptest.NewRequestWithContext(t.Context(), "OPTIONS", "/", nil), nil, "", 204)
	if len(preflight.Result().Cookies()) > 0 {
		t.Fatal("preflight received cookie")
	}
	for _, values := range [][]string{{"DELETE", "PATCH"}, {"PUT", "PUT"}, {"", "DELETE"}} {
		form := url.Values{"_method": values, "authenticity_token": {token}}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		send(r, cookie, "a", 400)
	}
	for _, method := range []string{"PUT", "PATCH", "DELETE", "delete", "Patch", "GET", "OPTIONS"} {
		form := url.Values{"_method": {method}, "authenticity_token": {token}}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if method == "GET" || method == "OPTIONS" {
			send(r, cookie, "a", 400)
			continue
		}
		if w := send(r, cookie, "a", 204); w.Header().Get("Method") != strings.ToUpper(method) {
			t.Fatal(method)
		}
	}
}

func TestDeleteForm(t *testing.T) {
	h := web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			testcases.WriteString(t, w, web.Token(r))
			return
		}
		if r.Method != "DELETE" || r.PostForm.Get("reason") != "done" {
			t.Fatal(r.Method, r.PostForm)
		}
		w.WriteHeader(204)
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	r := httptest.NewRequestWithContext(t.Context(), "DELETE", "/", strings.NewReader("reason=done&authenticity_token="+w.Body.String()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(w.Result().Cookies()[0])
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
}

// Use a fixed secret and mask so a valid token stays in the mutation corpus.
func FuzzFormProtection(f *testing.F) {
	secret := make([]byte, sha256.Size)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("grail.csrf.v1\x00"))
	token := base64.RawURLEncoding.EncodeToString(mac.Sum(make([]byte, sha256.Size)))
	f.Add(token, "_method=DELETE")
	f.Add(token, "_method=PATCH&_method=DELETE")
	f.Add("", "authenticity_token="+token)
	f.Add(token, "bad=%ZZ")
	f.Add("bad", "_method=PATCH")
	f.Fuzz(func(t *testing.T, header, body string) {
		if len(header)+len(body) > 8192 {
			return
		}
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-CSRF-Token", header)
		r.Header.Set("Cookie", "grail_csrf="+base64.RawURLEncoding.EncodeToString(secret))
		w := httptest.NewRecorder()
		method := ""
		web.FormProtection{MaxBytes: 1024}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method = r.Method
			w.WriteHeader(http.StatusNoContent)
		})).ServeHTTP(w, r)
		form, err := url.ParseQuery(body)
		valid := func(s string) bool {
			b, decodeStringErr := base64.RawURLEncoding.DecodeString(s)
			if decodeStringErr != nil || len(b) != 64 || base64.RawURLEncoding.EncodeToString(b) != s {
				return false
			}
			for i := range 32 {
				b[i] ^= b[32+i]
			}
			return hmac.Equal(b[:32], mac.Sum(nil))
		}
		want := strings.ToUpper(form.Get("_method"))
		if err != nil || len(body) > 1024 || len(form["_method"]) > 1 || !valid(header) && !valid(form.Get("authenticity_token")) {
			want = ""
		} else {
			switch want {
			case "":
				want = http.MethodPost
			case "PUT", "PATCH", "DELETE":
			default:
				want = ""
			}
		}
		if method != want || (w.Code == http.StatusNoContent) != (want != "") {
			t.Fatal(method, w.Code, want)
		}
	})
}

func TestSessionCookie(t *testing.T) {
	const session web.SessionCookie = "login"
	for _, secure := range []bool{false, true} {
		origin, prefix := "http://shop.test", ""
		if secure {
			origin, prefix = "https://shop.test", "__Host-"
		}
		r := httptest.NewRequestWithContext(t.Context(), "GET", origin, nil)
		if secure {
			r.Header.Set("Cookie", "login=untrusted")
		}
		if session.Token(r) != "" {
			t.Fatal("accepted an unprefixed session over HTTPS")
		}
		for _, token := range []string{"opaque-123", ""} {
			w := httptest.NewRecorder()
			if err := session.Set(w, r, token); err != nil {
				t.Fatal(err)
			}
			cookies := w.Result().Cookies()
			if len(cookies) != 2 || cookies[0].Name != prefix+"login" || cookies[0].Value != token || (cookies[0].MaxAge < 0) != (token == "") || cookies[1].Name != prefix+"grail_csrf" || cookies[1].MaxAge >= 0 {
				t.Fatal("session and CSRF cookies did not change together", cookies)
			}
			for _, c := range cookies {
				if c.Secure != secure || !c.HttpOnly || c.Domain != "" || c.Path != "/" || c.SameSite != http.SameSiteLaxMode {
					t.Fatalf("incorrect host cookie attributes for %q on %s", c.Name, origin)
				}
			}
			if token != "" {
				r.AddCookie(cookies[0])
				if session.Token(r) != token {
					t.Fatal("lost session token")
				}
			}
		}
		w := httptest.NewRecorder()
		until := time.Now().Add(24 * time.Hour)
		if err := session.SetUntil(w, r, "opaque-123", until); err != nil {
			t.Fatal(err)
		}
		if c := w.Result().Cookies()[0]; c.Name != prefix+"login" || c.MaxAge < 86390 || c.MaxAge > 86400 || !c.Expires.Equal(until.UTC().Truncate(time.Second)) {
			t.Error("the browser won't keep the session until", until, c)
		}
		for _, name := range []web.SessionCookie{"", "bad name", "__Host-login", "grail_csrf"} {
			w := httptest.NewRecorder()
			if name.Set(w, r, "value") == nil || len(w.Header()) != 0 {
				t.Fatal(name)
			}
		}
		for _, value := range []string{"bad;value", strings.Repeat("a", 4096)} {
			w := httptest.NewRecorder()
			if session.Set(w, r, value) == nil || len(w.Header()) != 0 {
				t.Fatal("invalid token changed cookies")
			}
		}
	}
}
