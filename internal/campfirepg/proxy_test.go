package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	app "github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/web"
)

func TestProxiedSession(t *testing.T) {
	t.Parallel()
	db := database(t)
	installed(t, db)
	h, err := web.TrustProxies(app.Config{Origin: "https://chat.example.org"}.Routes(db), "10.0.0.0/8")
	check(t, err)
	browser := newBrowser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "10.20.1.1:4500"
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", "198.51.100.100, 192.0.2.9, 10.1.2.3")
		r.Header.Set("Sec-Fetch-Dest", "document")
		h.ServeHTTP(w, r)
	}))
	css := browser.request("/assets/campfire.css", nil, nil)
	expect(t, css, 200, "")
	if len(browser.cookies) != 0 || css.Header().Get("Cache-Control") == "no-store" {
		t.Fatal("asset went through form protection")
	}
	const destination = "/rooms/1?q=tea%20time"
	expect(t, browser.request(destination, nil, nil), 302, "/session/new")
	back := browser.cookies["__Host-return_to"]
	if back == nil || !back.Secure || !back.HttpOnly || back.Domain != "" || back.Path != "/" || back.MaxAge != 900 {
		t.Fatal("missing secure return path")
	}
	expect(t, browser.request("/session/new", nil, nil), 200, "")
	before := browser.cookies["__Host-grail_csrf"]
	if before == nil || !before.Secure || !before.HttpOnly {
		t.Fatal("missing secure CSRF cookie")
	}
	expect(t, browser.request("/session", url.Values{"email_address": {"ada@example.org"}, "password": {"secret123456"}}, nil), 302, destination)
	if browser.cookies["__Host-return_to"] != nil {
		t.Fatal("return path survived login")
	}
	session := browser.cookies["__Host-session_token"]
	if session == nil || !session.Secure || !session.HttpOnly || session.Domain != "" || session.Path != "/" {
		t.Fatal("missing secure session cookie")
	}
	if browser.cookies["__Host-grail_csrf"] != nil {
		t.Fatal("CSRF secret survived login")
	}
	s, err := chat.Sessions.Order(chat.Sessions.ID.Desc()).First(t.Context(), db)
	check(t, err)
	if s.IPAddress != "192.0.2.9" {
		t.Fatal(s.IPAddress)
	}
	expect(t, browser.request("/rooms/1", nil, nil), 200, "")
	invite := browser.request("/account/edit", nil, nil)
	expect(t, invite, 200, "")
	if !strings.Contains(invite.Body.String(), "https://chat.example.org/join/") {
		t.Fatal("invite did not use configured origin")
	}
	after := browser.cookies["__Host-grail_csrf"]
	if after == nil || after.Value == before.Value {
		t.Fatal("CSRF secret reused")
	}
	expect(t, browser.request("/session", url.Values{"_method": {"DELETE"}}, nil), 302, "/")
	if browser.cookies["__Host-session_token"] != nil || browser.cookies["__Host-grail_csrf"] != nil {
		t.Fatal("private cookies survived logout")
	}
}

func TestPublicOrigin(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"https://chat.example.org:443", "https://chat.example.org:443/", "http://[::1]:8080", ""} {
		want := strings.TrimSuffix(raw, "/")
		if raw == "" {
			want = app.Origin
		}
		if got, err := publicOrigin(raw); err != nil || got != want {
			t.Errorf("%q got %q %v", raw, got, err)
		}
	}
	for _, raw := range []string{"https://user@host", "https://host/path", "https://host?", "http://host#", "//host", "javascript:foo", "https://:80", "https://host:90000"} {
		if _, err := publicOrigin(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestBrowserReturnAfterLogin(t *testing.T) {
	db := browserDatabase(t)
	installed(t, db)
	browserScenario(t, db, "return_after_login", "")
}
