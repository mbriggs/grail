package web_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/testdb"
)

func TestBrowserCampfire(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	secret := strings.Repeat("de", 32)
	t.Setenv("RESET_KEY", secret)
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	links, err := domain.NewInvitationsByMail(secret)
	if err != nil {
		t.Fatal(err)
	}
	// Only the test process can poll mail. The app never serves the outbox.
	inbox := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var link string
		sender := domain.PasswordMailer{Origin: "https://campfire.example", From: "team@example.org", Deliver: func(_ context.Context, m mailer.Message) error {
			_, link, _ = strings.Cut(m.Body, "https://campfire.example")
			return nil
		}}
		poll, err := sender.VerificationPoll(db, links)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if ok, err := poll(r.Context()); !ok || err != nil {
			http.Error(w, "missing mail", 500)
			return
		}
		_, _ = w.Write([]byte(link))
	}))
	defer inbox.Close()
	server := httptest.NewServer(app)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	defer app.Sockets.Shutdown(ctx)
	cmd := exec.CommandContext(ctx, "node", "testdata/room.mjs", server.URL, inbox.URL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
