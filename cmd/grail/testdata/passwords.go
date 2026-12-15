package web_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"example.com/shop/domain"
	"example.com/shop/web"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"golang.org/x/crypto/bcrypt"
	// database import
)

// Run only in TestNewApp's disposable shop. Drain owns the entire reset queue.
func TestPasswordReset(t *testing.T) {
	ctx := t.Context()
	// open shop
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	t.Setenv("RESET_KEY", strings.Repeat("ab", 32))
	links, err := domain.NewPasswords(os.Getenv("RESET_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	const email = "reset@example.org"
	hash, err := bcrypt.GenerateFromPassword([]byte("old password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	user, err := domain.Users.Create(ctx, db, domain.Users.EmailAddress.Set(email), domain.Users.PasswordDigest.Set(string(hash)))
	if err != nil {
		t.Fatal(err)
	}
	var messages []mailer.Message
	delivery := domain.PasswordMailer{Passwords: links, From: "support@example.org", Origin: "https://shop.example", Deliver: func(_ context.Context, m mailer.Message) error {
		if _, err := m.Encode(time.Now()); err != nil {
			return err
		}
		messages = append(messages, m)
		return nil
	}}
	poll, err := delivery.Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	worker := job.Worker{Queues: []job.Poll{poll}}
	drain := func() string {
		messages = nil
		if err := worker.Drain(ctx); err != nil {
			t.Fatal(err)
		}
		if len(messages) != 1 || messages[0].Recipient != email {
			t.Fatalf("unexpected deliveries: %d", len(messages))
		}
		link := regexp.MustCompile("https://shop[.]example/passwords/[A-Za-z0-9_-]+/edit").FindString(messages[0].Body)
		if link == "" || !strings.Contains(string(messages[0].HTML), link) {
			t.Fatal("inconsistent reset URLs")
		}
		return strings.TrimPrefix(link, "https://shop.example")
	}
	handler := web.Routes(db)
	var csrf string
	var cookie *http.Cookie
	request := func(path string, values url.Values, status int) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if values != nil {
			method = "POST"
			values.Set("authenticity_token", csrf)
		}
		r := httptest.NewRequestWithContext(ctx, method, "https://other.example"+path, strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s returned %d, want %d", method, w.Code, status)
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == "__Host-grail_csrf" {
				cookie = c
			}
		}
		if m := regexp.MustCompile(`name="authenticity_token" value="([^"]+)"`).FindStringSubmatch(w.Body.String()); m != nil {
			csrf = m[1]
		}
		return w
	}
	request("/passwords/new", nil, 200)
	send := func(address string, status int) string {
		return request("/passwords", url.Values{"email_address": {address}}, status).Header().Get("Location")
	}
	if send("missing@example.org", 303) != send("RESET@example.org", 303) {
		t.Fatal("account disclosure")
	}
	change := func(address string) {
		if n, err := domain.Users.Where(domain.Users.ID.Eq(user.ID)).UpdateAll(ctx, db, domain.Users.EmailAddress.Set(address)); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	change("changed@example.org")
	if err := worker.Drain(ctx); err != nil || len(messages) != 0 {
		t.Fatal("stale delivery", err)
	}
	change(email)
	var sessions []string
	for range 2 {
		token, err := domain.SignIn(ctx, db, email, "old password", "")
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, token)
	}
	send(email, 303)
	path := drain()
	send(email, 303)
	alternate := drain()
	for range 6 {
		send("missing@example.org", 303)
	}
	send(email, 429)
	if request(path, nil, 200).Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("missing referrer policy")
	}
	update := strings.TrimSuffix(path, "/edit")
	values := url.Values{"_method": {"PATCH"}, "password": {"changed password"}, "password_confirmation": {"wrong"}}
	if strings.Contains(request(update, values, 422).Body.String(), "changed password") {
		t.Fatal("password leaked")
	}
	values.Set("password_confirmation", "changed password")
	if got := request(update, values, 303).Header().Get("Location"); got != "/session/new" {
		t.Fatal("reset failed")
	}
	for _, token := range sessions {
		if _, err := domain.Resume(ctx, db, token); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatal("session survived", err)
		}
	}
	for _, link := range []string{path, alternate, "/passwords/bad/edit"} {
		if request(link, nil, 302).Header().Get("Location") != "/passwords/new?expired=1" {
			t.Fatal("accepted invalid link")
		}
	}
	request("/passwords/new", nil, 200)
	if request(update, values, 303).Header().Get("Location") != "/passwords/new?expired=1" {
		t.Fatal("accepted replay")
	}
	if _, err := domain.SignIn(ctx, db, email, "changed password", ""); err != nil {
		t.Fatal(err)
	}
	// browser reset
}
