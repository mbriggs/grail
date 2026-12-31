package web_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"example.com/shop/domain"
	"example.com/shop/internal/testapp"
	"example.com/shop/web"
	"example.com/shop/web/controllers"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	adapter "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/web/webtest"
	"golang.org/x/crypto/bcrypt"
)

// Run only in TestNewApp's disposable shop. Drain owns the entire reset queue.
func TestPasswordReset(t *testing.T) {
	if path := domain.PasswordResetMember("a/b%2Fc+d ?#"); path != "/passwords/a%2Fb%252Fc+d%20%3F%23" {
		t.Fatalf("reset token must occupy one segment, got %q", path)
	}
	ctx := t.Context()
	pool := testapp.Database(t)
	db := adapter.Wrap(pool)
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
	outbox, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer outbox.Close()
	delivery := domain.PasswordMailer{Passwords: links, From: "Shop <support@example.org>", Origin: "https://shop.example", Deliver: mailer.FileDelivery(outbox)}
	// Fail once before local capture. The worker never receives the HTTP context.
	var attempts []string
	var logs bytes.Buffer
	var sending []string
	provider := delivery.Deliver
	temporary := errors.New("provider rejected reset@example.org")
	delivery.Deliver = func(ctx context.Context, m mailer.Message) error {
		if m.From.Name != "Shop" || m.From.Address != "support@example.org" || !strings.HasSuffix(m.ID, "@example.org") {
			t.Error("incorrect configured sender or message ID")
		}
		attempts = append(attempts, job.CurrentEnvironment(ctx).RequestID)
		sending = append(sending, m.ID)
		if len(attempts) == 1 {
			return job.NotApplied(temporary) // Anything less certain fails the job for good.
		}
		return provider(ctx, m)
	}
	poll, err := delivery.Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx = job.WithObserver(ctx, job.LogEvents(slog.New(slog.NewJSONHandler(&logs, nil))))
	worker := job.Worker{Queues: []job.Poll{poll}}
	receive := func(ctx context.Context) (string, error) {
		if err := worker.Drain(ctx); err != nil {
			return "", err
		}
		return resetLink(outbox, email)
	}
	drain := func() string {
		t.Helper()
		path, err := receive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, "https://other.example")
	if !strings.Contains(client.Get("/session/new", 200).Body.String(), `href="/passwords/new"`) {
		t.Fatal("missing password recovery link")
	}
	requestForm := client.Get("/passwords/new", 200)
	if !strings.Contains(requestForm.Body.String(), `action="/passwords"`) {
		t.Fatal("wrong reset form action")
	}
	if requestForm.Header().Get("Referrer-Policy") != "no-referrer" || requestForm.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing reset request privacy headers")
	}
	// The shop compresses its pages, but not one that shows a secret.
	compressed := func(path string) bool {
		if size := client.Get(path, 200).Body.Len(); size < 1024 {
			t.Fatal("too short to compress anyway:", path, size)
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		return client.Do(r, 200).Header().Get("Content-Encoding") == "gzip"
	}
	if !compressed("/session/new") {
		t.Fatal("the sign-in page isn't compressed")
	}
	csrf := webtest.Token(t, requestForm)
	var requestID string
	send := func(address string, status int) string {
		response := client.Post("/passwords", url.Values{"email_address": {address}, "authenticity_token": {csrf}}, status)
		requestID = response.Header().Get("X-Request-ID")
		return response.Header().Get("Location")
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
	if err := worker.Drain(ctx); err != nil {
		t.Fatal("stale delivery", err)
	}
	if files, err := fs.ReadDir(outbox.FS(), "."); err != nil || len(files) != 0 {
		t.Fatal("unexpected delivery", err)
	}
	change(email)
	var sessions []string
	for range 2 {
		session, err := domain.SignIn(ctx, db, email, "old password", "")
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, session.Token)
	}
	send(email, 303)
	if err := worker.Drain(ctx); !errors.Is(err, temporary) {
		t.Fatal("expected failed delivery", err)
	}
	if len(attempts) != 1 || requestID == "" || attempts[0] != requestID {
		t.Fatal("missing request ID on first delivery")
	}
	// release retry
	path := drain()
	if len(attempts) != 2 || attempts[1] != requestID || sending[0] != sending[1] {
		t.Fatal("lost request or message identity during retry")
	}
	if !strings.Contains(logs.String(), requestID) || strings.Contains(logs.String(), email) || strings.Contains(logs.String(), csrf) || strings.Contains(logs.String(), path) {
		t.Fatal("missing correlation or leaked reset data")
	}
	firstID := requestID
	send(email, 303)
	alternate := drain()
	if len(sending) != 3 || sending[2] == sending[0] {
		t.Fatal("a new reset reused a previous message ID")
	}
	if len(attempts) != 3 || requestID == "" || requestID == firstID || attempts[2] != requestID || job.CurrentEnvironment(ctx).RequestID != "" {
		t.Fatal("another reset inherited a previous request ID")
	}
	// Three requests were for this address, so another gets the same answer and no email.
	if got := send(email, 303); got != "/passwords/new?sent=1" {
		t.Fatal("the limit for one address shows:", got)
	}
	if err := worker.Drain(ctx); err != nil || len(attempts) != 3 {
		t.Fatal("sent more than three emails to one address", len(attempts), err)
	}
	for range 5 {
		send("missing@example.org", 303)
	}
	send(email, 429)
	form := client.Get(path, 200)
	if form.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("missing referrer policy")
	}
	if compressed(path) {
		t.Fatal("the size of the page can give away the reset link")
	}
	resetToken := strings.TrimPrefix(strings.TrimSuffix(path, "/edit"), "/passwords/")
	update := "/passwords"
	if err := links.Check(ctx, db, resetToken); err != nil {
		t.Fatalf("body reset token: %v", err)
	}
	if !strings.Contains(form.Body.String(), `action="`+update+`"`) {
		t.Fatal("wrong password update action")
	}
	values := url.Values{"token": {resetToken}, "authenticity_token": {webtest.Token(t, form)}, "_method": {"PATCH"}, "password": {"changed password"}, "password_confirmation": {"wrong"}}
	if strings.Contains(client.Post(update, values, 422).Body.String(), "changed password") {
		t.Fatal("password leaked")
	}
	values.Set("password_confirmation", "changed password")
	done := client.Post(update, values, 303)
	if got := done.Header().Get("Location"); got != "/session/new" {
		t.Fatal("reset failed")
	}
	// Guesses elsewhere may have used up the attempts that sign-in allows for this address.
	if webtest.Cookie(t, done, "__Host-known_browser").Value == "" {
		t.Fatal("the browser that reset the password isn't known")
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
	values.Set("authenticity_token", client.GetToken("/passwords/new"))
	if client.Post(update, values, 303).Header().Get("Location") != "/passwords/new?expired=1" {
		t.Fatal("accepted replay")
	}
	if _, err := domain.SignIn(ctx, db, email, "changed password", ""); err != nil {
		t.Fatal(err)
	}
	t.Run("Portrait", func(t *testing.T) {
		checkPortrait(t, controllers.ApplicationController{DB: db}, email, user.ID)
	})
	// browser reset
}

// Use the link from the complete local message, just as a developer would.
func resetLink(outbox *os.Root, email string) (string, error) {
	files, err := fs.ReadDir(outbox.FS(), ".")
	if err != nil {
		return "", err
	}
	if len(files) != 1 || !strings.HasSuffix(files[0].Name(), ".eml") {
		return "", errors.New("expected one reset email")
	}
	name := files[0].Name()
	data, err := outbox.ReadFile(name)
	if err != nil {
		return "", err
	}
	msg, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil || msg.Header.Get("To") != email {
		return "", errors.New("unexpected reset recipient")
	}
	media, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || media != "multipart/alternative" {
		return "", errors.New("expected reset alternatives")
	}
	reader := multipart.NewReader(msg.Body, params["boundary"])
	var link string
	for _, kind := range []string{"text/plain", "text/html"} {
		part, err := reader.NextPart()
		if err != nil || !strings.HasPrefix(part.Header.Get("Content-Type"), kind) {
			return "", errors.New("unexpected reset part")
		}
		body, err := io.ReadAll(part)
		if err != nil {
			return "", err
		}
		url := regexp.MustCompile("https://shop[.]example/passwords/[A-Za-z0-9_-]+/edit").FindString(string(body))
		if url == "" || link != "" && url != link {
			return "", errors.New("inconsistent reset URLs")
		}
		link = url
	}
	if _, err := reader.NextPart(); err != io.EOF {
		return "", errors.New("unexpected reset trailer")
	}
	return strings.TrimPrefix(link, "https://shop.example"), outbox.Remove(name)
}
