package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/examples/campfire/testdata"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
)

func TestBackupRecovery(t *testing.T) {
	ctx := t.Context()
	source := filepath.Join(t.TempDir(), "live.db")
	t.Setenv("GRAIL_SQLITE_PATH", source)
	runner := migrate.Runner{SQLitePath: source, Sources: []fs.FS{database.Migrations}}
	if err := runner.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	raw := testdata.BundledDiscord(t)
	file, err := storage.SpoolUpload(bytes.NewReader(raw), "channels.zip", "application/zip", int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	id, err := chat.StartImport(ctx, db, 1, file)
	if err != nil {
		t.Fatal(err)
	}

	// A backup must see the committed archive and job without waiting for
	// the next writer or including its uncommitted deletion.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM grail_jobs_pending"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "chat #1.db")
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		occupied := filepath.Join(t.TempDir(), "chat.db")
		if err := os.WriteFile(occupied+suffix, []byte("previous"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run(ctx, []string{occupied}); !errors.Is(err, fs.ErrExist) {
			t.Fatalf("accepted stale %s: %v", suffix, err)
		}
		if _, err := os.Stat(occupied); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("published an unsafe backup", err)
		}
	}
	if err := run(ctx, []string{target}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{target}); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("reused backup path: %v", err)
	}
	t.Setenv("GRAIL_SQLITE_PATH", target)
	restored, err := boot.Database(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	poll := chat.ImportJobs(restored, 1024)
	if ok, err := poll(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	progress, err := chat.ImportProgress(ctx, restored, id)
	if err != nil || progress.Status != "completed" || progress.RoomsImported != 2 {
		t.Fatal(progress, err)
	}
	if ok, err := poll(ctx); ok || err != nil {
		t.Fatalf("duplicate job: %v, %v", ok, err)
	}
}
