package web_test

import (
	"context"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPushSubscriptions(t *testing.T) {
	t.Parallel()
	t.Run("register", func(t *testing.T) { registerPush(t, false) })
	t.Run("refresh", func(t *testing.T) { registerPush(t, true) })

	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/users/me/push_subscriptions"
	client := webtest.New(t, app, "http://campfire.example")
	client.Get(path, 302)
	client.SetSession(controllers.SessionCookie, token)
	csrf := client.GetToken("/users/me/profile")
	if _, execErr := db.ExecContext(t.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES (1,'https://example.org/mine','key','secret','<script>bad</script>',1,1),
 (2,'https://example.org/other','key','secret','other',1,1)`); execErr != nil {
		t.Fatal(execErr)
	}
	body := client.Get(path, 200).Body.String()
	if !strings.Contains(body, "example.org/mine") || strings.Contains(body, "example.org/other") || strings.Contains(body, "secret") || strings.Contains(body, "<script>bad") {
		t.Fatal(body)
	}
	if !strings.Contains(body, "Unknown browser") {
		t.Fatal("missing fallback label")
	}
	if _, execErr := db.ExecContext(t.Context(), "UPDATE push_subscriptions SET user_agent=? WHERE user_id=1", "Mozilla/5.0 (iPhone; private comment) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1"); execErr != nil {
		t.Fatal(execErr)
	}
	body = client.Get(path, 200).Body.String()
	if !strings.Contains(body, "Safari 18.0 on iPhone") || strings.Contains(body, "private comment") {
		t.Fatal("expected the saved device label without user-agent comments")
	}
	const opera = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/137.0 Safari/537.36 OPR/117.0"
	if _, execErr := db.ExecContext(t.Context(), "UPDATE push_subscriptions SET user_agent=? WHERE user_id=1", opera); execErr != nil {
		t.Fatal(execErr)
	}
	if page := client.Get(path, 200).Body.String(); !strings.Contains(page, "Opera 117.0 on Linux") {
		t.Error("missing saved Opera version and system")
	}
	send := func(body string, status int) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("X-CSRF-Token", csrf)
		client.Do(req, status)
	}
	send(`{"push_subscription":{"endpoint":"https://example.org/mine","p256dh_key":"key","auth_key":"secret"}}`, 422)
	send(`{"push_subscription":{"endpoint":"a","endpoint":"b"}}`, 400)
	send(`{"other":{}}`, 400)
	send(`{"push_subscription":null}`, 400)
	send(`{"push_subscription":{"endpoint":"https://example.org/new","p256dh_key":"key","auth_key":"secret"}}`, 422)
	if row, findErr := accounts.PushSubscriptions.Find(t.Context(), records, 1); findErr != nil || row.UpdatedAt != 1 {
		t.Fatal("invalid endpoint was refreshed", findErr)
	}
	client.Post(path, url.Values{"authenticity_token": {csrf}, "push_subscription[endpoint]": {"https://example.org/mine"}, "push_subscription[p256dh_key]": {"key"}, "push_subscription[auth_key]": {"secret"}}, 422)
	if !strings.Contains(body, path+"/1/test_notifications") {
		t.Fatal(body)
	}
	client.Post(path+"/2/test_notifications", url.Values{"authenticity_token": {csrf}}, 404)
	client.Post(path+"/1/test_notifications", url.Values{"authenticity_token": {csrf}}, 303)
	for _, id := range []string{"2", "1"} {
		w := client.Post(path+"/"+id, url.Values{"authenticity_token": {csrf}, "_method": {"DELETE"}}, 303)
		if w.Header().Get("Location") != path {
			t.Fatal(w.Header())
		}
	}
	rows, err := accounts.PushSubscriptions.All(t.Context(), records)
	if err != nil || len(rows) != 1 || rows[0].UserID != 2 {
		t.Fatal("cross-account delete", err)
	}
	if err := accounts.SignOut(t.Context(), events.Store{DB: records}, token, ""); err != nil {
		t.Fatal(err)
	}
	send(`{"push_subscription":{"endpoint":"https://example.org/new"}}`, 303)
}

// A session can end between the controller filter and the write. Hold
// registration at the same point as Once's subscription.valid? tests.
func registerPush(t *testing.T, existing bool) {
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	logout := false
	app, err := web.RoutesWithPushLookup(records, func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		if logout {
			if err := accounts.SignOut(ctx, events.Store{DB: records}, token, ""); err != nil {
				t.Fatal(err)
			}
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const endpoint = "https://fcm.googleapis.com/fcm/send/device"
	fields := url.Values{
		"authenticity_token":            {client.GetToken("/users/me/profile")},
		"push_subscription[endpoint]":   {endpoint},
		"push_subscription[p256dh_key]": {"123"},
		"push_subscription[auth_key]":   {"456"},
	}
	submit := func(agent string, status int) {
		t.Helper()
		r := webtest.Form(t, "POST", "/users/me/push_subscriptions", fields)
		r.Header.Set("User-Agent", agent)
		client.Do(r, status)
	}
	var refreshed int64
	if existing {
		submit("first", 200)
		if _, execErr := db.ExecContext(t.Context(), "UPDATE push_subscriptions SET updated_at=1"); execErr != nil {
			t.Fatal(execErr)
		}
		submit("second", 200)
		device, soleErr := accounts.PushSubscriptions.Sole(t.Context(), records)
		if soleErr != nil || device.UserID != 1 || device.Endpoint != endpoint || device.AuthKey != "456" || device.P256dhKey != "123" || device.UserAgent != "first" || device.UpdatedAt <= 1 {
			t.Fatal("registration or refresh lost device fields", soleErr)
		}
		refreshed = device.UpdatedAt
	}
	logout = true
	submit("late", 401)
	rows, err := accounts.PushSubscriptions.All(t.Context(), records)
	if err != nil || existing && (len(rows) != 1 || rows[0].UpdatedAt != refreshed) || !existing && len(rows) != 0 {
		t.Fatal("signed-out request changed subscriptions", err)
	}
}
