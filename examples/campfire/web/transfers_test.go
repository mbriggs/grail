package web_test

import (
	"encoding/base64"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSessionTransfer(t *testing.T) {
	t.Parallel()
	db, admin, member := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	client := signedIn(t, app, member)
	for _, path := range []string{"/users/1", "/users/2"} {
		if strings.Contains(client.Get(path, 200).Body.String(), "/session/transfers/") {
			t.Fatal("member saw a recovery link")
		}
	}
	client.SetSession(controllers.SessionCookie, admin)
	page := client.Get("/users/2", 200)
	if !strings.Contains(page.Body.String(), origin+"/session/transfers/") || page.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing protected administrator recovery link")
	}
	token, err := accounts.TransferToken(t.Context(), records, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	visitor := client.NewSession()
	const prefix = "/session/transfers/"
	form := visitor.Get(prefix+token, 200)
	if form.Header().Get("Referrer-Policy") != "no-referrer" || form.Header().Get("Cache-Control") != "no-store" || strings.Count(form.Body.String(), "<form ") != 1 {
		t.Fatal("transfer form")
	}
	visitor.Get("/users/me/profile", 302)
	fields := url.Values{"_method": {"PUT"}}
	visitor.Post(prefix+token, fields, 403)
	fields.Set("authenticity_token", webtest.Token(t, form))
	fields.Set("token", token)
	visitor.Post(prefix+"invalid?token="+url.QueryEscape(token), fields, 400)
	fields.Set("token", "invalid")
	visitor.Post(prefix+"invalid", fields, 400)
	visitor.Get("/users/me/profile", 302)
	// Background requests must leave the last navigation intact.
	for _, request := range []struct{ method, dest, frame string }{
		{"GET", "", "messages"},
		{"GET", "image", ""},
		{"GET", "empty", ""},
		{"HEAD", "", ""},
	} {
		r := httptest.NewRequestWithContext(t.Context(), request.method, "/rooms/1", nil)
		r.Header.Set("Sec-Fetch-Dest", request.dest)
		r.Header.Set("Turbo-Frame", request.frame)
		for _, cookie := range visitor.Do(r, 302).Result().Cookies() {
			if cookie.Name == "sign_in_destination" {
				t.Fatalf("%+v replaced the destination", request)
			}
		}
	}
	response := visitor.Post(prefix+token, fields, 302)
	webtest.AssertRedirect(t, response, "/users/me/profile")
	if response.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("transfer redirect")
	}
	if !strings.Contains(visitor.Get("/users/me/profile", 200).Body.String(), "pat@example.org") {
		t.Fatal("wrong session")
	}
	expectHome := func(browser *webtest.Session) {
		t.Helper()
		fields.Set("authenticity_token", browser.GetToken(prefix+token))
		webtest.AssertRedirect(t, browser.Post(prefix+token, fields, 302), "/")
	}
	// Neither a subsequent transfer nor a different browser inherits the destination.
	expectHome(visitor)
	expectHome(client.NewSession())
	// A new request for home or a URL too large for a cookie must clear
	// the old target without preventing sign-in.
	for _, path := range []string{"/", "/rooms/1?q=" + strings.Repeat("x", 4096)} {
		guest := client.NewSession()
		guest.Get("/users/me/profile", 302)
		guest.Get(path, 302)
		expectHome(guest)
	}
	if err := accounts.SetBan(t.Context(), events.Store{DB: records}, 1, 2, true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(client.Get("/users/2", 200).Body.String(), prefix) {
		t.Fatal("recovery link for banned user")
	}
}

func TestQRCode(t *testing.T) {
	t.Parallel()
	db, _, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "http://campfire.example")
	path := func(s string) string { return "/qr_code/" + base64.URLEncoding.EncodeToString([]byte(s)) }
	client.Get("/qr_code/not-base64!", 400)
	client.Get(path("http://example.org/"+strings.Repeat("a", 3000)), 400)
	for _, target := range []string{"https://example.org", "https://example.org/session/transfers/private", "https://example.org/session/password_resets/private", "https://example.org/join/secret"} {
		w := client.Get(path(target), 200)
		policy := "private, no-store"
		if target == "https://example.org" {
			policy = "public, max-age=31556952"
		}
		if w.Header().Get("Content-Type") != "image/svg+xml" || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Cache-Control") != policy || !strings.HasPrefix(w.Body.String(), "<svg ") || strings.Contains(w.Body.String(), target) {
			t.Fatal("invalid QR response")
		}
	}
}

func TestBrowserTransfers(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Setenv("APP_VERSION", "v2 & beta")
	db, admin, member := twoReaders(t)
	runRoomBrowser(t, db, "transfers", admin, member)
}

func TestTransferReports(t *testing.T) {
	t.Parallel()
	db, _, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.TransferToken(t.Context(), records, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "http://campfire.example")
	path := "/session/transfers/" + token
	csrf := client.GetToken(path)
	fields := url.Values{"authenticity_token": {csrf}, "_method": {"PUT"}}
	checkLinkFailure(t, db, client, path, "/session/transfers/{token}", fields, token)
	client.Get("/users/me/profile", 302)
}
