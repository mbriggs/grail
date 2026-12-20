package testdb

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"

	"modernc.org/sqlite"
)

func TestSQLiteReplyDriver(t *testing.T) {
	replies := SQLiteReplies{Base: &sqlite.Driver{}, DSN: ":memory:"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := replies.Connect(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if replies.Driver() != replies.Base {
		t.Fatal("connector changed driver identity")
	}
	c, err := replies.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	}()
	db, ok := c.(interface {
		driver.Conn
		driver.ConnBeginTx
		driver.ConnPrepareContext
		driver.ExecerContext
		driver.QueryerContext
		driver.Pinger
		driver.SessionResetter
		driver.Validator
	})
	if !ok {
		t.Fatal("fault wrapper dropped SQLite driver methods")
	}
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.ResetSession(t.Context()); err != nil || !db.IsValid() {
		t.Fatal("session cannot be reused", err)
	}
}
