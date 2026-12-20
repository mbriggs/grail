package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestEncryptedCookie(t *testing.T) {
	k, k2 := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	for _, name := range []string{"", "bad name", "__Host-x"} {
		if _, err := NewEncryptedCookie[string](name, k); err == nil {
			t.Fatal(name)
		}
	}
	old, err := NewEncryptedCookie[string]("notice", k)
	if err != nil {
		t.Fatal(err)
	}
	current, _ := NewEncryptedCookie[string]("notice", k, k2)
	other, _ := NewEncryptedCookie[string]("alert", k)
	save := func(deadline time.Time) *http.Cookie {
		w := httptest.NewRecorder()
		if err := old.Set(w, httptest.NewRequestWithContext(t.Context(), "GET", "https://store/", nil), "private", deadline); err != nil {
			t.Fatal(err)
		}
		c := w.Result().Cookies()[0]
		if c.Name != "__Host-notice" || !c.HttpOnly || !c.Secure || c.Domain != "" || c.Path != "/" || c.SameSite != http.SameSiteLaxMode || strings.Contains(c.Value, "private") {
			t.Fatal(c)
		}
		return c
	}
	c := save(time.Now().Add(time.Minute))
	req := httptest.NewRequestWithContext(t.Context(), "GET", "https://store/", nil)
	req.AddCookie(c)
	if got, rotated, err := current.GetWithRotation(req); err != nil || !rotated || got != "private" {
		t.Fatal(got, rotated, err)
	}
	if got, rotated, err := old.GetWithRotation(req); err != nil || rotated || got != "private" {
		t.Fatal(got, rotated, err)
	}
	w := httptest.NewRecorder()
	if got, err := current.Take(w, req); err != nil || got != "private" {
		t.Fatal(got, err)
	}
	if gone := w.Result().Cookies()[0]; gone.MaxAge != -1 || gone.Name != c.Name || !gone.Secure {
		t.Fatal(gone)
	}
	check := func(codec *EncryptedCookie[string], scheme, name, value string) {
		r := httptest.NewRequestWithContext(t.Context(), "GET", scheme+"://store/", nil)
		r.Header.Set("Cookie", name+"="+value)
		if got, rotated, err := codec.GetWithRotation(r); !errtree.Exact(err, http.ErrNoCookie) || rotated || got != "" {
			t.Fatal(got, err)
		}
	}
	check(current, "https", c.Name, c.Value+"x")
	check(current, "https", c.Name, save(time.Unix(1, 0)).Value)
	check(current, "http", "notice", c.Value)
	check(other, "https", "__Host-alert", c.Value)
	w = httptest.NewRecorder()
	if err := current.Set(w, req, strings.Repeat("x", 4096), time.Time{}); !errtree.Exact(err, ErrCookieOverflow) || len(w.Result().Cookies()) != 0 {
		t.Fatal(err)
	}
}

// Action Dispatch passes JSON bytes through MessageEncryptor::NullSerializer.
func TestRailsCookie(t *testing.T) {
	// #nosec G101 -- Fixed Rails fixture generated with the test key below.
	const token = "FuL3m5E4GMYUvZHw0CV717+wdC4xabocMNIXra51xR3dosmr8MtXDZYkZrOR5JXOK3PMga1P1Z6ToRFl1HKbKfTAktSS4Ka0ydlUCn3DNc53sngz6ewY6q2LUcwtBN23rjbu--m8iqLswLop+XdU80--Nt2ojMC05Jrv4AiDaaaz7Q=="
	c, err := NewEncryptedCookie[string]("notice", bytes.Repeat([]byte("x"), 32))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "https://store/", nil)
	r.Header.Set("Cookie", "__Host-notice="+url.QueryEscape(token))
	if got, err := c.Get(r); err != nil || got != "private" {
		t.Fatal(got, err)
	}
}

func TestRailsReadsGoCookie(t *testing.T) {
	lib := testcases.Reference(t, "GRAIL_ACTIVE_SUPPORT_LIB")
	c, err := NewEncryptedCookie[string]("notice", bytes.Repeat([]byte("x"), 32))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := c.Set(w, httptest.NewRequestWithContext(t.Context(), "GET", "https://store/", nil), "private", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+lib, "-ractive_support", "-ractive_support/message_encryptor", "-ruri", "-e", `
reader = ActiveSupport::MessageEncryptor.new("x"*32, cipher: "aes-256-gcm", serializer: ActiveSupport::MessageEncryptor::NullSerializer)
data = reader.decrypt_and_verify(URI.decode_www_form_component(STDIN.read), purpose: "cookie.__Host-notice")
abort "bad value" unless JSON.parse(data) == "private"`)
	cmd.Stdin = strings.NewReader(w.Result().Cookies()[0].Value)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}
