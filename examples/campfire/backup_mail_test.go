package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestRestoredMailIdentity(t *testing.T) {
	ctx := t.Context()
	live := testapp.Database(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const ada = "ada@example.org"
	_, err := accounts.SetUp(ctx, live, accounts.Registration{Name: "Ada", Email: ada, Password: "secret123456"})
	check(err)
	_, err = live.ExecContext(t.Context(), "UPDATE accounts SET verify_email_addresses=1")
	check(err)
	invite, err := accounts.Invitations.Find(ctx, sqlite.Wrap(live), 1)
	check(err)
	links, err := accounts.NewMailLinks(strings.Repeat("ab", 32))
	check(err)
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	check(err)
	defer testcases.Close(t, root)
	save := mailer.FileDelivery(root)
	deliver := func(db *sql.DB, address string) string {
		t.Helper()
		var delivered string
		worker := accounts.AccountMailer{
			Origin: "https://campfire.example", From: "team@example.org",
			Deliver: func(ctx context.Context, m mailer.Message) error {
				delivered = m.ID
				return save(ctx, m)
			},
		}
		poll, pollErr := worker.Poll(db, links)
		check(pollErr)
		send := func() {
			t.Helper()
			delivered = ""
			worked, opErr := poll(ctx)
			check(opErr)
			if !worked || delivered == "" {
				t.Fatal("missing mail job")
			}
		}
		send()
		replay := delivered
		check(accounts.RequestReset(ctx, db, ada))
		check(accounts.RequestVerification(ctx, db, invite.Code, address))
		send()
		send()
		return replay
	}

	// A request already queued in the snapshot is the same delivery.
	// Requests made afterwards are distinct, even when SQLite reuses job IDs.
	check(accounts.RequestReset(ctx, live, ada))
	t.Setenv("GRAIL_SQLITE_PATH", testdb.SQLitePath(t, live))
	path := filepath.Join(t.TempDir(), "copy.db")
	backup(t, path, nil)
	before := deliver(live, "one@example.org")
	restored, err := sqlite.OpenPool(ctx, path)
	check(err)
	defer testcases.Close(t, restored)
	after := deliver(restored, "two@example.org")
	if before != after {
		t.Error("replayed mail changed identity")
	}
	entries, err := os.ReadDir(dir)
	check(err)
	if len(entries) != 5 {
		t.Fatalf("got %d outbox files, want five distinct deliveries", len(entries))
	}
}
