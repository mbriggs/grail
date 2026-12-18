package web_test

import (
	"bytes"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestAccountSwitches(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	admin := signedIn(t, app, token)
	read := func() accounts.AccountDetails {
		t.Helper()
		details, err := (accounts.Viewer{UserID: 1, Administrator: true}).AccountSettings(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		return details
	}
	before := read()
	const key = "account[restrict_room_creation]"
	fields := url.Values{"_method": {"PATCH"}, "authenticity_token": {webtest.Token(t, admin.Get("/account/edit", 200))}, "account[voice_notes_enabled]": {"0"}}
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
	app, err := web.Routes(db)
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
