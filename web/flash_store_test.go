package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestFlashStore(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	newKey := bytes.Repeat([]byte{2}, 32)
	store := func(keys ...[]byte) *FlashStore[string] {
		s, err := NewFlashStore[string]("flash", time.Minute, keys...)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if _, err := NewFlashStore[string]("flash", 0, key); err == nil {
		t.Fatal("zero lifetime")
	}
	old, both, current := store(key), store(key, newKey), store(newKey)
	request := func(c *http.Cookie) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "https://shop.test/products", nil)
		if c != nil {
			r.AddCookie(c)
		}
		return r
	}
	save := func(s *FlashStore[string], r *http.Request) *http.Cookie {
		t.Helper()
		w := httptest.NewRecorder()
		if err := s.Redirect(r, "/products", 0, "saved")(w); err != nil {
			t.Fatal(err)
		}
		return w.Result().Cookies()[0]
	}
	r := request(nil)
	c := save(old, r)
	if strings.Contains(c.Value, "saved") || !c.Secure || c.Name != "__Host-flash" || c.Expires.IsZero() {
		t.Fatal(c)
	}
	r = request(c)
	if msg, ok := both.Take(httptest.NewRecorder(), r); !ok || msg != "saved" {
		t.Fatal("could not read old key")
	}
	rotated := save(both, r)
	if !rotated.Secure || !rotated.HttpOnly || rotated.SameSite != http.SameSiteLaxMode {
		t.Fatal("lost flash cookie attributes during rotation", rotated)
	}
	r = request(rotated)
	w := httptest.NewRecorder()
	if msg, ok := current.Take(w, r); !ok || msg != "saved" || len(old.load(r)) != 0 {
		t.Fatal("rotation", msg)
	}
	if gone := w.Result().Cookies()[0]; gone.MaxAge != -1 {
		t.Fatal("not expired", gone)
	}
	r = request(nil)
	r.Header.Set("Cookie", rotated.Name+"="+rotated.Value+"x")
	if _, ok := current.Take(httptest.NewRecorder(), r); ok {
		t.Fatal("tampered")
	}
	w = httptest.NewRecorder()
	if err := current.Redirect(r, "/products", 0, strings.Repeat("x", 4096))(w); !errors.Is(err, ErrCookieOverflow) || len(w.Result().Cookies()) != 0 {
		t.Fatal("overflow", err)
	}
}

func TestFlashFromRailsSessionValue(t *testing.T) {
	store, err := NewFlashStore[string]("flash", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	var input flashValue[string]
	if err := json.Unmarshal([]byte(`{"discard":["farewell"],"flashes":{"greeting":"Hello","farewell":"Goodbye"}}`), &input); err != nil {
		t.Fatal(err)
	}
	if err := store.cookie.Set(w, r, input, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	r.AddCookie(w.Result().Cookies()[0])
	if f := store.load(r); !maps.Equal(f, map[string]string{"greeting": "Hello"}) {
		t.Fatal(f)
	}
}

// Compare the same sequence of controller actions against the sibling Rails checkout.
func TestRailsFlashLifecycle(t *testing.T) {
	out := testcases.RailsFixture(t, []string{"activesupport", "actionpack"}, nil, "-ractive_support", "-raction_dispatch/middleware/flash", "-rjson", "-e", `
klass = ActionDispatch::Flash::FlashHash
flash = klass.new
flash["/products"] = "saved"
following = klass.from_session_value(flash.to_session_value)
puts JSON.generate([flash.to_session_value, following.to_hash, klass.from_session_value(following.to_session_value).to_hash])`)
	var want []json.RawMessage
	if err := json.Unmarshal(out, &want); err != nil || len(want) != 3 {
		t.Fatal(err, string(out))
	}
	var stored flashValue[string]
	var visible, expired map[string]string
	if json.Unmarshal(want[0], &stored) != nil || json.Unmarshal(want[1], &visible) != nil || json.Unmarshal(want[2], &expired) != nil {
		t.Fatal(string(out))
	}
	store, err := NewFlashStore[string]("flash", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	post := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
	if err = store.Redirect(post, "/products", 0, "saved")(w); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/products", nil)
	r.AddCookie(w.Result().Cookies()[0])
	got, err := store.cookie.Get(r)
	if err != nil || len(got.Discard) != len(stored.Discard) || !maps.Equal(got.Flashes, stored.Flashes) {
		t.Fatal(got, stored)
	}
	response := httptest.NewRecorder()
	msg, ok := store.Take(response, r)
	if !ok || msg != visible["/products"] || response.Result().Cookies()[0].MaxAge >= 0 || len(expired) != 0 {
		t.Fatal(msg, string(out))
	}
}

func TestFlashClockSkew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, err := NewFlashStore[string]("flash", time.Minute, bytes.Repeat([]byte{1}, 32))
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), "GET", "https://store/", nil)
		w := httptest.NewRecorder()
		if commitErr := store.Redirect(req, "/", 0, "saved")(w); commitErr != nil {
			t.Fatal(commitErr)
		}
		cookies := w.Result().Cookies()
		// A client clock two minutes fast sees Expires already in the past.
		time.Sleep(2 * time.Minute)
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		jar.SetCookies(req.URL, cookies)
		got := jar.Cookies(req.URL)
		if len(got) != 1 {
			t.Fatal("client discarded a fresh flash")
		}
		// On the server, two real minutes of elapsed time still invalidate it.
		req.AddCookie(got[0])
		if _, ok := store.Take(httptest.NewRecorder(), req); ok {
			t.Fatal("expired flash replayed")
		}
		time.Sleep(time.Minute)
		if len(jar.Cookies(req.URL)) != 0 {
			t.Fatal("client retained expired flash")
		}
	})
}

func TestFlashDestination(t *testing.T) {
	s, err := NewFlashStore[int]("alerts", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	seed := httptest.NewRecorder()
	const path = "/join/a%2Fb"
	const target = path + "?token=secret#form"
	if err := s.Redirect(httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), target, 0, 0)(seed); err != nil {
		t.Fatal(err)
	}
	if seed.Code != http.StatusSeeOther || seed.Header().Get("Location") != target {
		t.Fatal(seed.Code, seed.Header())
	}
	cookie := seed.Result().Cookies()[0]
	for _, tc := range []struct {
		method, target string
		match          bool
	}{
		{"GET", "/join/a/b", false},
		{"HEAD", path, false},
		{"POST", path, false},
		{"GET", path + "?tab=1", true},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, tc.target, nil)
		r.AddCookie(cookie)
		if got := s.load(r); !maps.Equal(got, map[string]int{path: 0}) {
			t.Fatal(got)
		}
		w := httptest.NewRecorder()
		value, ok := s.Take(w, r)
		if value != 0 || ok != tc.match {
			t.Errorf("%s %s returned %d, %t", tc.method, tc.target, value, ok)
		}
		cookies := w.Result().Cookies()
		if tc.match {
			if len(cookies) != 1 || cookies[0].Name != cookie.Name || cookies[0].MaxAge >= 0 {
				t.Error("missing cookie deletion")
			}
		} else if len(cookies) != 0 {
			t.Errorf("%s %s changed the cookie", tc.method, tc.target)
		}
	}
}

func TestFlashRedirectFailure(t *testing.T) {
	s, err := NewFlashStore[string]("alerts", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
	for _, tc := range []struct {
		path   string
		value  string
		status int
	}{
		{path: "//outside.example", status: 302, value: "saved"},
		{path: "/profile", status: 200, value: "saved"},
		{path: "/profile", status: 302, value: strings.Repeat("x", 4096)},
	} {
		w := httptest.NewRecorder()
		err := s.Redirect(r, tc.path, tc.status, tc.value)(w)
		if err == nil || len(w.Header()) != 0 || w.Code != 200 {
			t.Errorf("%s %d: %v, status %d, headers %v", tc.path, tc.status, err, w.Code, w.Header())
		}
	}
}
