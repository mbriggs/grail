package web_test

import (
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSessionQueries(t *testing.T) {
	t.Parallel()
	db, _, _ := twoReaders(t)
	pool, takeCount := testdb.SQLiteQueries(t, db)
	app, err := web.Routes(sqlite.Wrap(pool))
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "https://shop.example")
	check := func(step string, want int64) {
		t.Helper()
		if got := takeCount(); got != want {
			t.Errorf("%s used %d statements, want %d", step, got, want)
		}
	}
	takeCount()
	page := client.Get("/session/new", 200)
	check("form", 1)
	form := url.Values{"email_address": {"ada@example.org"}, "password": {"wrong"}, "authenticity_token": {webtest.Token(t, page)}}
	client.Post("/session", form, 401)
	check("rejection", 3)
	for _, password := range []string{strings.Repeat("a", 73), strings.Repeat("茶", 25)} {
		form.Set("password", password)
		client.Post("/session", form, 401)
		check("oversized password skips user lookup", 2)
	}
	form.Set("password", "secret123456")
	client.Post("/session", form, 302)
	check("login", 5)
	client.Get("/rooms", 302)
	check("authenticated room index", 2)
	client.Get("/users/me/profile", 200)
	check("session, profile, memberships and transfer link", 4)
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/users/me/profile", nil)
	r.Header.Set("Turbo-Frame", "profile-avatar")
	frame := client.Do(r, 200)
	check("session and avatar", 2)
	if !slices.Contains(frame.Header().Values("Vary"), "Turbo-Frame") ||
		!strings.Contains(frame.Body.String(), `id="profile-avatar"`) ||
		strings.Contains(frame.Body.String(), "/session/transfers/") ||
		strings.Contains(frame.Body.String(), "ada@example.org") {
		t.Error("expected only the avatar form")
	}
}
