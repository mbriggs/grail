package cable_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"grail/cable"
	"grail/internal/testdb"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestTopicValidation(t *testing.T) {
	for _, name := range []string{"", "a\x00b", "\xff", strings.Repeat("é", 4000)} {
		if err := cable.Publish(t.Context(), nil, name); err == nil {
			t.Fatal("invalid topic")
		}
	}
}

func TestListener(t *testing.T) {
	db := testdb.Postgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	config := db.Config().ConnConfig.Copy()
	config.RuntimeParams["application_name"] = "grail_test_listener"
	config.OnNotification = func(*pgconn.PgConn, *pgconn.Notification) {
		t.Error("application callback ran on the dedicated listener")
	}
	h := &cable.Hub{IdleInterval: 20 * time.Millisecond, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ch:
		}
	}
	ready := h.Ready()
	done := make(chan struct{})
	go func() { defer close(done); h.Listen(ctx, config) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("listener stuck")
		}
	}()
	wait(ready)
	wait(h.Ready())
	if config.OnNotification == nil {
		t.Fatal("caller configuration modified")
	}
	pid := func() int {
		var id int
		check(t, db.QueryRow(ctx, "SELECT pid FROM pg_stat_activity WHERE datname=current_database() AND application_name='grail_test_listener'").Scan(&id))
		return id
	}
	before := pid()
	topics := []string{"x'y", "2"}
	notices, stop := h.Subscribe(topics...)
	defer stop()
	topics[0] = "changed"
	barrier, unsub := h.Subscribe("barrier")
	defer unsub()
	tx, err := db.Begin(ctx)
	check(t, err)
	check(t, cable.Publish(ctx, tx, "x'y"))
	check(t, cable.Publish(ctx, db, "barrier"))
	wait(barrier)
	if len(notices) > 0 {
		t.Fatal("delivered uncommitted notification")
	}
	check(t, tx.Rollback(ctx))
	check(t, cable.Publish(ctx, db, "barrier"))
	wait(barrier)
	if len(notices) > 0 {
		t.Fatal("delivered rollback")
	}
	time.Sleep(80 * time.Millisecond)
	if pid() != before || len(notices) > 0 {
		t.Fatal("idle probe caused reconnect")
	}
	tx, err = db.Begin(ctx)
	check(t, err)
	check(t, cable.Publish(ctx, tx, "x'y"))
	check(t, tx.Commit(ctx))
	wait(notices)
	_, err = db.Exec(ctx, "SELECT pg_terminate_backend($1)", before)
	check(t, err)
	wait(notices)
	wait(barrier)
	if pid() == before {
		t.Fatal("no reconnect")
	}
	check(t, cable.Publish(ctx, db, "2"))
	wait(notices)
	stop()
	check(t, cable.Publish(ctx, db, "x'y"))
	check(t, cable.Publish(ctx, db, "barrier"))
	wait(barrier)
	if len(notices) != 0 {
		t.Fatal("unsubscribe lost original topic")
	}
}
