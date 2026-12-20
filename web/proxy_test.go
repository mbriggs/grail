package web_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/web"
)

func TestForwardingBoundary(t *testing.T) {
	store, err := web.NewFlashStore[string]("grail_flash", time.Minute, bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	inner := web.Forms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Client", web.RemoteIP(r))
		flash := store.Load(r)
		if r.URL.Path == "/consume" {
			notice, _ := flash.Get("notice")
			w.Header().Set("Notice", notice)
		} else {
			flash.Set("notice", "Saved")
		}
		if commitErr := store.Commit(w, r, flash); commitErr != nil {
			t.Fatal(commitErr)
		}
		w.WriteHeader(204)
	}))
	if _, trustProxiesErr := web.TrustProxies(inner, "10.0.0.0/8, bad"); trustProxiesErr == nil {
		t.Fatal("invalid proxy configuration accepted")
	}
	h, err := web.TrustProxies(inner, "10.0.0.0/8, 2001:db8:1::/48")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		peer   string
		chain  []string
		scheme string
		tls    bool
		want   string
		secure bool
	}{
		{"192.0.2.5:42", []string{"198.51.100.1"}, "https", false, "192.0.2.5", false},
		{"192.0.2.5:42", nil, "http", true, "192.0.2.5", true},
		{"10.1.2.3:42", []string{"junk, 198.51.100.1", "2001:db8:1::2, 10.2.3.4"}, "https", false, "198.51.100.1", true},
		{"[::ffff:10.1.2.3]:42", []string{"198.51.100.9, 192.0.2.6"}, "http", false, "192.0.2.6", false},
		{"[2001:db8:1::1]:42", []string{"2001:db8:2::1"}, "https", false, "2001:db8:2::1", true},
		{"10.1.2.3:42", []string{"192.0.2.1, unknown"}, "https", false, "", false},
		{"10.1.2.3:42", []string{"192.0.2.1"}, "https, http", false, "", false},
		{"10.1.2.3:42", []string{"192.0.2.1"}, "HTTPS", false, "", false},
		{"10.1.2.3:42", []string{"192.0.2.1"}, "HtTpS", true, "", false},
		{"10.1.2.3:42", nil, "https", false, "", false},
	} {
		target := "http://app.test/"
		if tc.tls {
			target = "https://app.test/"
		}
		r := httptest.NewRequestWithContext(t.Context(), "GET", target, nil)
		r.RemoteAddr = tc.peer
		for _, v := range tc.chain {
			r.Header.Add("X-Forwarded-For", v)
		}
		r.Header.Set("X-Forwarded-Proto", tc.scheme)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if tc.want == "" {
			if w.Code != 400 {
				t.Fatal(tc, w.Code)
			}
			continue
		}
		if w.Code != 204 || w.Header().Get("Client") != tc.want {
			t.Fatal(tc, w.Code, w.Header())
		}
		cookies := w.Result().Cookies()
		if len(cookies) != 2 {
			t.Fatal(cookies)
		}
		next := r.Clone(t.Context())
		next.URL.Path = "/consume"
		for _, c := range cookies {
			next.AddCookie(c)
			if c.Secure != tc.secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" || strings.HasPrefix(c.Name, "__Host-") != tc.secure {
				t.Fatal(tc, c.Name)
			}
		}
		w = httptest.NewRecorder()
		h.ServeHTTP(w, next)
		cleared := w.Result().Cookies()
		name := "grail_flash"
		if tc.secure {
			name = "__Host-" + name
		}
		if w.Header().Get("Notice") != "Saved" || len(cleared) != 1 || cleared[0].Name != name || cleared[0].MaxAge >= 0 || cleared[0].Secure != tc.secure {
			t.Fatal(tc, w.Header())
		}
	}
}

// Earlier values may be client supplied. Once the first untrusted hop
// is reached, changing that prefix must not affect the chosen address.
func FuzzForwardedPrefix(f *testing.F) {
	f.Add("192.0.2.12")
	f.Add(",garbage, 10.0.0.9")
	h, err := web.TrustProxies(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Client", web.RemoteIP(r))
	}), "10.0.0.0/8")
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, prefix string) {
		if len(prefix) > 8192 {
			return
		}
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.RemoteAddr = "10.0.0.1:80"
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", prefix+", 192.0.2.3, 10.0.0.2")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Header().Get("Client"); got != "192.0.2.3" {
			t.Fatalf("unexpected client %q", got)
		}
	})
}

func FuzzProxyHeaders(f *testing.F) {
	f.Add("192.0.2.1", "https")
	f.Add("::ffff:192.0.2.1", "http")
	f.Add("invalid, 10.0.0.3", "https")
	f.Add("fe80::1%eth0", "https")
	f.Add("", "http, https")
	h, err := web.TrustProxies(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Client", web.RemoteIP(r))
		if web.IsHTTPS(r) {
			w.Header().Set("Secure", "yes")
		}
		w.WriteHeader(http.StatusNoContent)
	}), "10.0.0.0/8")
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, chain, proto string) {
		if len(chain)+len(proto) > 8192 {
			return
		}
		for _, peer := range []string{"192.0.2.4", "10.0.0.1"} {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			r.RemoteAddr = peer + ":80"
			r.Header.Set("X-Forwarded-Proto", proto)
			r.Header.Set("X-Forwarded-For", chain)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			client := w.Header().Get("Client")
			secure := w.Header().Get("Secure") == "yes"
			if peer == "192.0.2.4" {
				if w.Code != 204 || client != peer || secure {
					t.Fatal("direct request trusted headers")
				}
				continue
			}
			addr, err := netip.ParseAddr(strings.TrimSpace(chain[strings.LastIndexByte(chain, ',')+1:]))
			if err != nil || addr.Zone() != "" || proto != "http" && proto != "https" {
				if w.Code != 400 || client != "" {
					t.Fatal("invalid last hop reached application")
				}
			} else if !strings.HasPrefix(addr.Unmap().String(), "10.") {
				if w.Code != 204 || client != addr.Unmap().String() || secure != (proto == "https") {
					t.Fatal("wrong client or scheme")
				}
			}
		}
	})
}
