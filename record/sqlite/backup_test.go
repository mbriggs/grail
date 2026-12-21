package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestBackupPublication(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	if _, execErr := db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY)"); execErr != nil {
		t.Fatal(execErr)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "items.db")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if backupErr := Backup(ctx, Wrap(db), path); !errors.Is(backupErr, context.Canceled) {
		t.Fatal(backupErr)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("canceled copy left %v: %v", files, err)
	}
	if backupErr := Backup(t.Context(), Wrap(db), path); backupErr != nil {
		t.Fatal(backupErr)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 != 0 || info.Size() == 0 {
		t.Fatal(info)
	}
	if backupErr := Backup(t.Context(), Wrap(db), path); !errors.Is(backupErr, os.ErrExist) {
		t.Fatal(backupErr)
	}
	files, err = os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("unexpected backup files %v: %v", files, err)
	}
}

// The database pool connects after Backup has created its temporary file.
// Change the directory at exactly that point, without a timer.
type backupConnector struct {
	base   driver.Driver
	before func() error
	source string
}

func (c backupConnector) Driver() driver.Driver { return c.base }
func (c backupConnector) Connect(context.Context) (driver.Conn, error) {
	if err := c.before(); err != nil {
		return nil, err
	}
	return c.base.Open(c.source)
}

func TestBackupFaults(t *testing.T) {
	source, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, source)
	for _, fault := range []error{syscall.ENOSPC, syscall.EACCES} {
		t.Run(fault.Error(), func(t *testing.T) {
			dir := t.TempDir()
			root, openErr := os.OpenRoot(dir)
			if openErr != nil {
				t.Fatal(openErr)
			}
			defer testcases.Close(t, root)
			target := filepath.Join(dir, "backup.db")
			failing := sql.OpenDB(backupConnector{base: source.Driver(), source: ":memory:", before: func() error {
				files, listErr := os.ReadDir(dir)
				if listErr != nil || len(files) != 1 {
					return errors.New("missing backup staging file")
				}
				name := files[0].Name()
				if errors.Is(fault, syscall.ENOSPC) {
					if writeErr := root.WriteFile(name, []byte("partial"), 0600); writeErr != nil {
						return writeErr
					}
				} else if removeErr := root.Remove(name); removeErr != nil {
					return removeErr
				}
				return fault
			}})
			defer testcases.Close(t, failing)
			backupErr := Backup(t.Context(), Wrap(failing), target)
			if !errors.Is(backupErr, fault) || errors.Is(backupErr, os.ErrNotExist) != errors.Is(fault, syscall.EACCES) {
				t.Fatalf("lost backup failure or cleanup cause: %v", backupErr)
			}
			if files, listErr := os.ReadDir(dir); listErr != nil || len(files) != 0 {
				t.Fatal("partial backup survived", files, listErr)
			}
			if retryErr := Backup(t.Context(), Wrap(source), target); retryErr != nil {
				t.Fatal("retry after interrupted backup", retryErr)
			}
		})
	}
}

// A previous database can leave a valid WAL behind even when its main
// file is gone. Opening a new backup beside it can replay unrelated data.
func TestBackupStaleWAL(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := func(name, value string) *sql.DB {
		t.Helper()
		path := filepath.Join(dir, name)
		pool, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { testcases.Close(t, pool) })
		if _, err := pool.ExecContext(ctx, `PRAGMA journal_mode=WAL;
 CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT);`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(ctx, "INSERT INTO items(name) VALUES(?)", value); err != nil {
			t.Fatal(err)
		}
		return pool
	}
	source := db("source.db", "current")
	db("previous.db", "previous")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, root)
	wal, err := root.ReadFile("previous.db-wal")
	if err != nil || len(wal) == 0 {
		t.Fatal("missing WAL", err)
	}
	target := filepath.Join(dir, "backup.db")
	reader := sql.OpenDB(backupConnector{
		base: source.Driver(), source: filepath.Join(dir, "source.db"),
		before: func() error { return root.WriteFile("backup.db-wal", wal, 0600) },
	})
	defer testcases.Close(t, reader)
	if backupErr := Backup(ctx, Wrap(reader), target); !errors.Is(backupErr, os.ErrExist) {
		t.Fatalf("published beside a stale WAL: %v", backupErr)
	}
	got, err := root.ReadFile("backup.db-wal")
	if err != nil || !bytes.Equal(got, wal) {
		t.Fatal("previous WAL changed", err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("backup published", err)
	}
	if matches, err := filepath.Glob(filepath.Join(dir, ".grail-backup-*")); err != nil || len(matches) > 0 {
		t.Fatal("temporary copy survived", matches, err)
	}
}
