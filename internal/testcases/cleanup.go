package testcases

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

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
