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

func TestFlashMessages(t *testing.T) {
	var f FlashMessages[string]
	f.Update(map[string]string{"notice": "saved", "alert": "low", "extra": "delete"})
	f.Delete("extra")
	f.Now("alert", "invalid")
	f.Discard("notice")
	f.Set("notice", "updated")
	delete(f.All(), "alert")
	if !maps.Equal(f.All(), map[string]string{"notice": "updated", "alert": "invalid"}) {
		t.Fatal(f.All())
	}
	if !maps.Equal(f.next, map[string]string{"notice": "updated"}) {
		t.Fatal(f.next)
	}
	f.Discard()
	f.Keep("alert", "missing")
	if !maps.Equal(f.next, map[string]string{"alert": "invalid"}) {
		t.Fatal(f.next)
	}
	f.Keep()
	if !maps.Equal(f.All(), f.next) {
		t.Fatal(f.next)
	}
	f.Replace(map[string]string{"empty": ""})
	if v, ok := f.Get("empty"); !ok || v != "" || len(f.All()) != 1 || len(f.next) != 1 {
		t.Fatal(f)
	}
	f.Clear()
	if len(f.All()) != 0 || len(f.next) != 0 {
		t.Fatal(f)
	}
}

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
	commit := func(s *FlashStore[string], r *http.Request, f *FlashMessages[string]) []*http.Cookie {
		t.Helper()
		w := httptest.NewRecorder()
		if err := s.Commit(w, r, f); err != nil {
			t.Fatal(err)
		}
		return w.Result().Cookies()
	}
	r := request(nil)
	f := old.Load(r)
	f.Now("alert", "invalid")
	if len(commit(old, r, f)) != 0 {
		t.Fatal("current-only message sent a cookie")
	}
	f.Set("notice", "saved")
	f.Set("other", "once")
	c := commit(old, r, f)[0]
	if strings.Contains(c.Value, "saved") || !c.Secure || c.Name != "__Host-flash" || c.Expires.IsZero() {
		t.Fatal(c)
	}
	r = request(c)
	f = both.Load(r)
	if !maps.Equal(f.All(), map[string]string{"notice": "saved", "other": "once"}) {
		t.Fatal(f)
	}
	f.Keep("notice")
	f.Now("other", "now")
	rotated := commit(both, r, f)
	if len(rotated) != 1 || !rotated[0].Secure || !rotated[0].HttpOnly || rotated[0].SameSite != http.SameSiteLaxMode {
		t.Fatal("lost flash cookie attributes during rotation", rotated)
	}
	r = request(rotated[0])
	f = current.Load(r)
	if !maps.Equal(f.All(), map[string]string{"notice": "saved"}) || len(old.Load(r).All()) != 0 {
		t.Fatal("rotation", f)
	}
	if gone := commit(current, r, f)[0]; gone.MaxAge != -1 {
		t.Fatal("not expired", gone)
	}
	r = request(nil)
	r.Header.Set("Cookie", rotated[0].Name+"="+rotated[0].Value+"x")
	f = current.Load(r)
	if len(f.All()) != 0 || commit(current, r, f)[0].MaxAge != -1 {
		t.Fatal("tampered")
	}
	f.Set("notice", strings.Repeat("x", 4096))
	w := httptest.NewRecorder()
	if err := current.Commit(w, r, f); !errors.Is(err, ErrCookieOverflow) || len(w.Result().Cookies()) != 0 {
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
	if f := store.Load(r); !maps.Equal(f.All(), map[string]string{"greeting": "Hello"}) || len(f.next) > 0 {
		t.Fatal(f)
	}
}

// Compare the same sequence of controller actions against the sibling Rails checkout.
func TestRailsFlashLifecycle(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-ractive_support", "-raction_dispatch/middleware/flash", "-rjson", "-e", `
klass = ActionDispatch::Flash::FlashHash
flash = klass.new
actions = [
  ->(f) { f.notice = "saved"; f.now.alert = "now"; f["extra"] = "old" },
  ->(f) { f.keep(:notice); f.discard(:extra); f.update(extra: "new"); f.now[:hint] = "here" },
  ->(f) { f.discard; f.keep; f.delete(:extra); f.alert = "warning" },
  ->(f) { f.replace("one" => "1", "two" => "2"); f.discard(:one) },
  ->(f) { f.now[:two] = "updated"; f.keep(:two) },
  ->(f) {},
  ->(f) {}
]
puts JSON.generate(actions.map { |action|
  action.call(flash)
  result = flash.to_hash
  flash = klass.from_session_value(flash.to_session_value)
  result
})`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var want []map[string]string
	if decodeErr := json.Unmarshal(out, &want); decodeErr != nil {
		t.Fatal(decodeErr, string(out))
	}
	actions := []func(*FlashMessages[string]){
		func(f *FlashMessages[string]) { f.Set("notice", "saved"); f.Now("alert", "now"); f.Set("extra", "old") },
		func(f *FlashMessages[string]) {
			f.Keep("notice")
			f.Discard("extra")
			f.Update(map[string]string{"extra": "new"})
			f.Now("hint", "here")
		},
		func(f *FlashMessages[string]) { f.Discard(); f.Keep(); f.Delete("extra"); f.Set("alert", "warning") },
		func(f *FlashMessages[string]) { f.Replace(map[string]string{"one": "1", "two": "2"}); f.Discard("one") },
		func(f *FlashMessages[string]) { f.Now("two", "updated"); f.Keep("two") },
		func(*FlashMessages[string]) {}, func(*FlashMessages[string]) {},
	}
	if len(actions) != len(want) {
		t.Fatal(want)
	}
	store, err := NewFlashStore[string]("flash", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	for i, action := range actions {
		f := store.Load(r)
		action(f)
		if !maps.Equal(f.All(), want[i]) {
			t.Fatalf("step %d got %v want %v", i, f.All(), want[i])
		}
		w := httptest.NewRecorder()
		if err := store.Commit(w, r, f); err != nil {
			t.Fatal(err)
		}
		r = httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		for _, cookie := range w.Result().Cookies() {
			if cookie.MaxAge >= 0 {
				r.AddCookie(cookie)
			}
		}
	}
}

func TestFlashClockSkew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, err := NewFlashStore[string]("flash", time.Minute, bytes.Repeat([]byte{1}, 32))
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), "GET", "https://store/", nil)
		f := store.Load(req)
		f.Set("notice", "saved")
		w := httptest.NewRecorder()
		if commitErr := store.Commit(w, req, f); commitErr != nil {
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
		if _, ok := store.Load(req).Get("notice"); ok {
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
		if got := s.Load(r).All(); !maps.Equal(got, map[string]int{path: 0}) {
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
