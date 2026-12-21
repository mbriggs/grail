package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestAdminReset(t *testing.T) {
	if os.Getenv("GRAIL_TEST_RESET_CHILD") == "1" {
		os.Args = []string{"reset-password", "ADA@example.org"}
		main()
		os.Exit(0)
	}
	t.Chdir(t.TempDir())
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "campfire.db")
	t.Setenv("GRAIL_SQLITE_PATH", path)
	runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{database.Migrations}}
	if err := runner.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := boot.Database(ctx)
	records := sqlite.Wrap(db)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	const email = "ada@example.org"
	first, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: email, Password: "old password"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := accounts.SignIn(ctx, db, email, "old password", "")
	if err != nil {
		t.Fatal(err)
	}
	execute := func(query string) {
		t.Helper()
		if _, execErr := db.ExecContext(ctx, query); execErr != nil {
			t.Fatal(execErr)
		}
	}
	execute(`INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,'https://push.example.org','key','auth','agent',1,1)`)
	remote, err := accounts.RemoteUser(1).Subscribe(ctx, cable.Stream{Source: cable.SQLite{DB: sqlite.Wrap(db)}}.Shared())
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	reset := func(address, input string) error {
		return run(ctx, []string{address}, strings.NewReader(input))
	}
	if runErr := run(ctx, []string{email, "secret"}, nil); runErr == nil || strings.Contains(runErr.Error(), "secret") {
		t.Fatal("accepted or exposed a password argument")
	}
	for _, input := range []string{"", "  \n", "first\nsecond", "trailing\r", strings.Repeat("茶", 25), "bad\x00"} {
		if !errors.Is(reset(email, input), accounts.ErrPassword) {
			t.Fatal("accepted invalid password")
		}
	}
	if resetErr := reset("unknown@example.org", "new password"); resetErr == nil {
		t.Fatal("unknown user")
	}
	execute("UPDATE users SET status='banned'")
	if resetErr := reset(email, "new password"); resetErr == nil {
		t.Fatal("reset banned user")
	}
	execute("UPDATE users SET status='active'")
	execute("UPDATE users SET role='bot'")
	if resetErr := reset(email, "new password"); resetErr == nil {
		t.Fatal("reset bot")
	}
	execute("UPDATE users SET role='administrator'")
	execute("CREATE TRIGGER keep_push BEFORE DELETE ON push_subscriptions BEGIN SELECT RAISE(ABORT,'push failure'); END")
	if resetErr := reset(email, "new password"); resetErr == nil {
		t.Fatal("accepted a partial reset")
	}
	execute("DROP TRIGGER keep_push")
	for _, token := range []string{first, second} {
		if _, resumeErr := accounts.Resume(ctx, records, token); resumeErr != nil {
			t.Fatal("lost session on rollback", resumeErr)
		}
	}
	if _, signInErr := accounts.SignIn(ctx, db, email, "old password", ""); signInErr != nil {
		t.Fatal("lost password on rollback", signInErr)
	}
	password := strings.Repeat("茶", 24)
	cmd := testcases.Reexec(ctx, "-test.run=^TestAdminReset$")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_RESET_CHILD=1")
	cmd.Stdin = strings.NewReader(password + "\r\n")
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(output) != "Password has been reset\n" {
		t.Fatal("unexpected password reset output")
	}
	if n, err := accounts.Sessions.Count(ctx, records); err != nil || n != 0 {
		t.Fatalf("remaining sessions %d: %v", n, err)
	}
	if n, err := accounts.PushSubscriptions.Count(ctx, records); err != nil || n != 0 {
		t.Fatalf("remaining endpoints %d: %v", n, err)
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if msg, err := remote.Next(wait); err != nil || msg.Position != 1 || string(msg.Payload) != `{"type":"disconnect","reconnect":true}` {
		t.Fatalf("disconnect %v: %v", msg, err)
	}
	if _, err := accounts.SignIn(ctx, db, email, "old password", ""); !errors.Is(err, accounts.ErrUnauthorized) {
		t.Fatal("old password survived", err)
	}
	if _, err := accounts.SignIn(ctx, db, email, password, ""); err != nil {
		t.Fatal(err)
	}
}
