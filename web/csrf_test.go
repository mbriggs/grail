package web_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"grail/web"
)

func TestMaskedSessionToken(t *testing.T) {
	h := web.FormProtection{SessionCookie: "session"}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			io.WriteString(w, web.Token(r))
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
			r.AddCookie(&http.Cookie{Name: "session", Value: session})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s got %d want %d: %s", r.Method, w.Code, status, w.Body)
		}
		return w
	}
	first := send(httptest.NewRequest("GET", "/", nil), nil, "a", 200)
	cookie := first.Result().Cookies()[0]
	token := first.Body.String()
	second := send(httptest.NewRequest("GET", "/", nil), cookie, "a", 200)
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
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"_method":"DELETE"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", test.value)
		r.Header.Set("Sec-Fetch-Site", test.site)
		w := send(r, cookie, test.session, test.status)
		if test.status == 204 && w.Header().Get("Method") != "POST" {
			t.Fatal("JSON interpreted as method override")
		}
	}
	r := httptest.NewRequest("POST", "/?authenticity_token="+token, nil)
	send(r, cookie, "a", 403)
	r = httptest.NewRequest("POST", "/", nil)
	r.Header.Set("Origin", "https://different.example")
	r.Header.Set("X-CSRF-Token", token)
	send(r, cookie, "a", 403)
	preflight := send(httptest.NewRequest("OPTIONS", "/", nil), nil, "", 204)
	if len(preflight.Result().Cookies()) > 0 {
		t.Fatal("preflight received cookie")
	}
	for _, method := range []string{"PUT", "PATCH", "DELETE", "GET", "OPTIONS"} {
		form := url.Values{"_method": {method}, "authenticity_token": {token}}
		r := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if method == "GET" || method == "OPTIONS" {
			send(r, cookie, "a", 400)
			continue
		}
		if w := send(r, cookie, "a", 204); w.Header().Get("Method") != method {
			t.Fatal(method)
		}
	}
}

func TestDeleteForm(t *testing.T) {
	h := web.Forms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			io.WriteString(w, web.Token(r))
			return
		}
		if r.Method != "DELETE" || r.PostForm.Get("reason") != "done" {
			t.Fatal(r.Method, r.PostForm)
		}
		w.WriteHeader(204)
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	r := httptest.NewRequest("DELETE", "/", strings.NewReader("reason=done&authenticity_token="+w.Body.String()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(w.Result().Cookies()[0])
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
}
