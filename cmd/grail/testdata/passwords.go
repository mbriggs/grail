package web_test

import (
	"context"
	"errors"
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
	"github.com/mbriggs/grail/web/webtest"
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
	client := webtest.New(t, web.Routes(db), "https://other.example")
	csrf := webtest.Token(t, client.Get("/passwords/new", 200))
	send := func(address string, status int) string {
		return client.Post("/passwords", url.Values{"email_address": {address}, "authenticity_token": {csrf}}, status).Header().Get("Location")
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
	form := client.Get(path, 200)
	if form.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("missing referrer policy")
	}
	update := strings.TrimSuffix(path, "/edit")
	values := url.Values{"authenticity_token": {webtest.Token(t, form)}, "_method": {"PATCH"}, "password": {"changed password"}, "password_confirmation": {"wrong"}}
	if strings.Contains(client.Post(update, values, 422).Body.String(), "changed password") {
		t.Fatal("password leaked")
	}
	values.Set("password_confirmation", "changed password")
	if got := client.Post(update, values, 303).Header().Get("Location"); got != "/session/new" {
		t.Fatal("reset failed")
	}
	for _, token := range sessions {
		if _, err := domain.Resume(ctx, db, token); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatal("session survived", err)
		}
	}
	for _, link := range []string{path, alternate, "/passwords/bad/edit"} {
		if client.Get(link, 302).Header().Get("Location") != "/passwords/new?expired=1" {
			t.Fatal("accepted invalid link")
		}
	}
	values.Set("authenticity_token", webtest.Token(t, client.Get("/passwords/new", 200)))
	if client.Post(update, values, 303).Header().Get("Location") != "/passwords/new?expired=1" {
		t.Fatal("accepted replay")
	}
	if _, err := domain.SignIn(ctx, db, email, "changed password", ""); err != nil {
		t.Fatal(err)
	}
	// browser reset
}
