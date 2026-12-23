package web_test

import (
	"bytes"
	"html"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestAccountVersion(t *testing.T) {
	db, admin, member := twoReaders(t)
	for _, tc := range []struct{ version, revision, want string }{
		{"v2 & beta", "abc123", "v2 & beta"},
		{" \t", "abc123", "abc123"},
		{"", "\u00a0", "0"},
	} {
		t.Setenv("APP_VERSION", tc.version)
		t.Setenv("GIT_REVISION", tc.revision)
		app, err := web.Routes(sqlite.Wrap(db))
		if err != nil {
			t.Fatal(err)
		}
		for _, token := range []string{admin, member} {
			w := signedIn(t, app, token).Get("/account/edit", 200)
			if got := w.Header().Get("X-Version"); got != tc.want {
				t.Errorf("X-Version = %q, want %q", got, tc.want)
			}
			badge := `<span class="version-badge">` + html.EscapeString(tc.want) + "</span>"
			if strings.Count(w.Body.String(), badge) != 1 {
				t.Errorf("expected one account badge for %q", tc.want)
			}
		}
	}
}

func TestAccountSettingsFrame(t *testing.T) {
	t.Parallel()
	db, admin, member := twoReaders(t)
	pool, count := testdb.SQLiteQueries(t, db)
	app, err := web.Routes(sqlite.Wrap(pool))
	if err != nil {
		t.Fatal(err)
	}
	check := func(token string, partial bool, frames ...string) {
		t.Helper()
		client := signedIn(t, app, token)
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/account/edit", nil)
		for _, id := range frames {
			r.Header.Add("Turbo-Frame", id)
		}
		count()
		w := client.Do(r, 200)
		queries := count()
		body := w.Body.String()
		t.Logf("frames %q, admin %t: %d bytes, %d queries", frames, token == admin, len(body), queries)
		if !slices.Contains(w.Header().Values("Vary"), "Turbo-Frame") ||
			strings.Contains(body, `id="settings"`) != (token == admin) ||
			strings.Contains(body, `id="people_1"`) == partial ||
			strings.Contains(body, "<!doctype html>") == partial {
			t.Errorf("wrong settings response for %q", frames)
		}
		if partial && queries != 2 {
			t.Errorf("expected session and settings reads, got %d", queries)
		}
	}
	check(admin, true, "settings")
	check(admin, false)
	check(admin, false, "other")
	check(admin, false, "settings", "settings")
	check(member, false, "settings")
}

func TestAccountSwitches(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	admin := signedIn(t, app, token)
	read := func() accounts.AccountDetails {
		t.Helper()
		details, err := (accounts.Viewer{UserID: 1, Administrator: true}).AccountSettings(t.Context(), records)
		if err != nil {
			t.Fatal(err)
		}
		return details
	}
	before := read()
	const key = "account[restrict_room_creation]"
	fields := url.Values{"_method": {"PATCH"}, "authenticity_token": {admin.GetToken("/account/edit")}, "account[voice_notes_enabled]": {"0"}}
	for _, values := range [][]string{{""}, {"1"}, {"true"}, {"false"}, {"0", "0"}, {"1", "0"}, {"1", "1"}, {"0", "true"}, {"0", "1", "1"}} {
		fields[key] = values
		admin.Post("/account", fields, 400)
		admin.Do(webtest.Multipart(t, "/account", fields), 400)
		if read() != before {
			t.Fatalf("changed settings for %q", values)
		}
	}
	for _, values := range [][]string{nil, {"0"}, {"0", "1"}} {
		fields[key] = values
		admin.Do(webtest.Multipart(t, "/account", fields, webtest.File{Field: key, Name: "setting.txt", Data: []byte("1")}), 400)
		if read() != before {
			t.Fatalf("accepted file with %q", values)
		}
	}
	delete(fields, key)
	fields.Set("account[join_code]", "ignored")
	admin.Post("/account", fields, 302)
	want := before
	want.VoiceNotesEnabled = false
	if read() != want {
		t.Fatal("partial edit changed unrelated settings")
	}
}

func TestRequestReport(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	admin := signedIn(t, app, token)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	before := slog.Default()
	defer slog.SetDefault(before)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	w := admin.Get("/account/edit?token=private-request-secret", 500)
	id := w.Header().Get("X-Request-ID")
	line := logs.String()
	if id == "" || !strings.Contains(line, "request_id="+id) || !strings.Contains(line, "source=application.action_dispatch") || strings.Contains(line, "private-request-secret") {
		t.Fatalf("unexpected report: %q", line)
	}
}
