package testcases

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

// WriteExecutable installs a private test command under dir and returns its path.
func WriteExecutable(t testing.TB, dir, name, script string) string {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer Close(t, root)
	if err := root.WriteFile(name, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, name)
}

// Close reports a failed close even when called by a defer after t.Fatal.
func Close(t testing.TB, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Errorf("close %T: %v", c, err)
	}
}

// CloseContext gives the resource a bounded shutdown even in t.Cleanup,
// where the test context has already been canceled.
func CloseContext(t testing.TB, c interface{ Close(context.Context) error }) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
	defer cancel()
	if err := c.Close(ctx); err != nil {
		t.Errorf("close %T: %v", c, err)
	}
}

// Rollback unwinds a database/sql transaction unless it already ended.
func Rollback(t testing.TB, tx *sql.Tx) {
	t.Helper()
	if err := tx.Rollback(); err != nil && !(errtree.Single(err, nil) && errors.Is(err, sql.ErrTxDone)) {
		t.Errorf("rollback: %v", err)
	}
}

// WriteString reports a partial fixture response, including failures on
// an HTTP handler goroutine where calling Fatal would stop the wrong goroutine.
func WriteString(t testing.TB, dst io.Writer, body string) {
	t.Helper()
	n, err := io.WriteString(dst, body)
	if err == nil && n != len(body) {
		err = io.ErrShortWrite
	}
	if err != nil {
		t.Errorf("write %T (%d/%d bytes): %v", dst, n, len(body), err)
	}
}
