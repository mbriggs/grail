package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/examples/campfire/testdata"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
)

func backup(t *testing.T, target string, want error) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "bin/grail", "db:backup", target).CombinedOutput()
	if want == nil {
		if err != nil {
			t.Fatalf("db:backup: %v\n%s", err, out)
		}
	} else if err == nil || !bytes.Contains(out, []byte(want.Error())) {
		t.Fatalf("db:backup wanted %v, got %v\n%s", want, err, out)
	}
}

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
	defer testcases.Close(t, db)
	if _, setUpErr := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); setUpErr != nil {
		t.Fatal(setUpErr)
	}
	raw := testdata.BundledDiscord(t)
	file, err := storage.SpoolUpload(bytes.NewReader(raw), "channels.zip", "application/zip", int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, file)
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
	defer testcases.Rollback(t, tx)
	if _, execErr := tx.ExecContext(t.Context(), "DELETE FROM grail_jobs_pending"); execErr != nil {
		t.Fatal(execErr)
	}
	target := filepath.Join(t.TempDir(), "chat #1.db")
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		occupied := filepath.Join(t.TempDir(), "chat.db")
		if writeFileErr := os.WriteFile(occupied+suffix, []byte("previous"), 0600); writeFileErr != nil {
			t.Fatal(writeFileErr)
		}
		backup(t, occupied, fs.ErrExist)
		if _, statErr := os.Stat(occupied); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatal("published an unsafe backup", statErr)
		}
	}
	backup(t, target, nil)
	if commitErr := tx.Commit(); commitErr != nil {
		t.Fatal(commitErr)
	}
	backup(t, target, fs.ErrExist)
	t.Setenv("GRAIL_SQLITE_PATH", target)
	restored, err := boot.Database(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, restored)
	poll, registerErr := chat.ImportJobs(restored, 1024)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, pollErr := poll(ctx); !ok || pollErr != nil {
		t.Fatal(ok, pollErr)
	}
	progress, err := chat.ImportProgress(ctx, restored, id)
	if err != nil || progress.Status != "completed" || progress.RoomsImported != 2 {
		t.Fatal(progress, err)
	}
	if ok, err := poll(ctx); ok || err != nil {
		t.Fatalf("duplicate job: %v, %v", ok, err)
	}
}
