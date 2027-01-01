package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestCableRetention(t *testing.T) {
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	_, err := db.ExecContext(t.Context(), `WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<501)
 INSERT INTO grail_cable_messages SELECT 'typing',n,x'01',unixepoch()-90000 FROM seq ORDER BY n`)
	if err != nil {
		t.Fatal(err)
	}
	stream := cable.Log{DB: records}
	if _, err := stream.Broadcast(ctx, "typing", []byte("fresh")); err != nil {
		t.Fatal(err)
	}
	poll := trimCable(records)
	for i, want := range []int{2, 1, 1} {
		worked, err := poll(ctx)
		if err != nil || worked != (i < 2) {
			t.Fatal(worked, err)
		}
		var count int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM grail_cable_messages").Scan(&count); err != nil || count != want {
			t.Fatalf("remaining %d, want %d: %v", count, want, err)
		}
	}
	if rows, err := stream.Read(ctx, "typing", 501, 1); err != nil || len(rows) != 1 || string(rows[0].Payload) != "fresh" {
		t.Fatal(rows, err)
	}
}

func TestMailOrigin(t *testing.T) {
	t.Setenv("TLS_DOMAIN", " first.example ,second.example")
	for base, want := range map[string]string{
		"https://chat.example:8443": "https://chat.example:8443",
		" ":                         "https://first.example",
		"":                          "https://first.example",
		"bad":                       "bad", // Let the mailer reject an explicit invalid address.
	} {
		t.Setenv("BASE_URL", base)
		if got := mailOrigin(); got != want {
			t.Errorf("BASE_URL=%q: got %q, want %q", base, got, want)
		}
	}
}

func TestJobConcurrency(t *testing.T) {
	for cpus, want := range map[int]int{1: 1, 2: 1, 3: 2, 4: 2, 5: 3, 12: 6} {
		if n, err := jobConcurrency("", cpus); err != nil || n != want {
			t.Errorf("%d CPUs: got %d, %v, want %d", cpus, n, err, want)
		}
	}
	for _, raw := range []string{"0", "-1", "1.5", "65536"} {
		if _, err := jobConcurrency(raw, 4); err == nil {
			t.Errorf("accepted JOB_CONCURRENCY=%s", raw)
		}
	}
}

func TestWorkerCheck(t *testing.T) {
	t.Chdir(t.TempDir())
	path := filepath.Join(t.TempDir(), "campfire.db")
	runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{database.Migrations}}
	if err := runner.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAIL_SQLITE_PATH", path)
	t.Setenv("VAPID_PUBLIC_KEY", "")
	t.Setenv("VAPID_PRIVATE_KEY", "")
	t.Setenv("RESET_KEY", "")
	t.Setenv("SMTP_ADDRESS", "")
	t.Setenv("TLS_DOMAIN", "")
	t.Setenv("SMTP_ENABLED", "")
	t.Setenv("MAX_ATTACHMENT_SIZE", "1MB")
	t.Setenv("JOB_CONCURRENCY", "2")
	if err := run([]string{"check"}); err != nil {
		t.Fatal(err)
	}
	// Public example from RFC 8291 Appendix A, for configuration only.
	t.Setenv("VAPID_PUBLIC_KEY", "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8")
	t.Setenv("VAPID_PRIVATE_KEY", "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw")
	t.Setenv("VAPID_CONTACT", "mailto:ops@example.org")
	t.Setenv("RESET_KEY", strings.Repeat("ad", 32))
	t.Setenv("RESET_OUTBOX", t.TempDir())
	t.Setenv("MAILER_FROM_ADDRESS", "campfire@example.org")
	t.Setenv("BASE_URL", "https://campfire.example")
	args := os.Args
	defer func() { os.Args = args }()
	os.Args = []string{args[0], "check"}
	main()
	t.Run("key before delivery", func(t *testing.T) {
		t.Setenv("RESET_KEY", "bad key")
		t.Setenv("RESET_OUTBOX", "")
		if err := run([]string{"check"}); err == nil || !strings.Contains(err.Error(), "RESET_KEY") {
			t.Fatalf("want RESET_KEY diagnostic before opening delivery, got %v", err)
		}
		t.Setenv("SMTP_ENABLED", "false")
		if err := run([]string{"check"}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("sender", func(t *testing.T) {
		for _, from := range []string{"team@équipe.example", strings.Repeat("a", 981) + " <team@example.org>"} {
			t.Setenv("MAILER_FROM_ADDRESS", from)
			if err := run([]string{"check"}); err == nil {
				t.Error("accepted a sender that cannot produce account mail")
			}
		}
	})
	t.Run("relay", func(t *testing.T) {
		t.Setenv("SMTP_ADDRESS", "smtp.example.org")
		if err := run([]string{"check"}); err == nil {
			t.Fatal("accepted local and remote delivery together")
		}
		t.Setenv("SMTP_ENABLED", "false")
		if err := run([]string{"check"}); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SMTP_ENABLED", "")
		t.Setenv("RESET_OUTBOX", "")
		t.Setenv("MAIL_ONLY_TO", "@example.org")
		t.Setenv("SMTP_PORT", "2525")
		t.Setenv("SMTP_DOMAIN", "")
		t.Setenv("SMTP_USERNAME", "campfire")
		t.Setenv("SMTP_PASSWORD", "secret")
		t.Setenv("SMTP_TLS", "false")
		t.Setenv("MAILER_FROM_ADDRESS", "Campfire <campfire@example.org>")
		t.Setenv("BASE_URL", "")
		t.Setenv("TLS_DOMAIN", "campfire.example, other.example")
		if err := run([]string{"check"}); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BASE_URL", "invalid")
		if err := run([]string{"check"}); err == nil {
			t.Fatal("ignored an invalid explicit public origin")
		}
		t.Setenv("BASE_URL", "https://campfire.example:8443")
		if err := run([]string{"check"}); err != nil {
			t.Fatal(err)
		}
	})
	for _, name := range []string{"JOB_CONCURRENCY", "MAX_ATTACHMENT_SIZE", "VAPID_PUBLIC_KEY", "VAPID_PRIVATE_KEY", "VAPID_CONTACT", "MAILER_FROM_ADDRESS", "BASE_URL", "RESET_KEY", "RESET_OUTBOX", "GRAIL_SQLITE_PATH"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "invalid")
			if err := run([]string{"check"}); err == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}

// A crash skips the socket close hook. An absent tab and a tab whose
// heartbeat paused must both be able to return until their session ends.
func TestControlRetention(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
		ctx := t.Context()
		db := testapp.Database(t)
		records := sqlite.Wrap(db)
		store := events.Store{DB: records}
		token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "UPDATE sessions SET expires_at=?", time.Now().Unix()+120); err != nil {
			t.Fatal(err)
		}
		enter := func(token string) chat.Visit {
			t.Helper()
			v, err := chat.Enter(ctx, store, token, 1)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		for range 501 {
			enter(token)
		}
		if _, err := db.ExecContext(t.Context(), `INSERT INTO sessions(user_id,token_digest,expires_at) VALUES(1,?,?)`, accounts.TokenDigest("other"), time.Now().Unix()+180); err != nil {
			t.Fatal(err)
		}
		paused, absent := enter("other"), enter("other")
		if err := absent.Absent(ctx, records); err != nil {
			t.Fatal(err)
		}
		poll := trimCable(records)
		sweep := func(work bool, want int64) {
			t.Helper()
			worked, err := poll(ctx)
			if err != nil || worked != work {
				t.Fatalf("worked=%t, want %t: %v", worked, work, err)
			}
			n, err := chat.Visits.Count(ctx, records)
			if err != nil || n != want {
				t.Fatalf("visits=%d, want %d: %v", n, want, err)
			}
		}
		time.Sleep(119 * time.Second)
		sweep(false, 503)
		time.Sleep(time.Second)
		poll = trimCable(records) // Worker restarts at the expiry boundary.
		sweep(true, 3)
		sweep(true, 2)
		sweep(false, 2)
		if err := paused.Refresh(ctx, records); err != nil {
			t.Fatal(err)
		}
		if err := absent.Present(ctx, store); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		sweep(true, 0)
	})
}

func TestIdleTrimSchedule(t *testing.T) {
	db := testapp.Database(t)
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(t.Context(), "PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if worked, err := trimCable(sqlite.Wrap(db))(t.Context()); worked || err != nil {
		t.Fatalf("idle sweep needed a writer: worked=%t err=%v", worked, err)
	}
}
