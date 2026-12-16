package actioncable_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestRemoteRetention(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t, cable.Migrations())
		exerciseRemoteRetention(t, cable.Postgres{DB: db}, func(n *int, topic *string) error {
			return db.QueryRow(t.Context(), "SELECT count(*),min(topic) FROM grail_cable.topics").Scan(n, topic)
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		log := sqliteLog(t)
		db := log.DB.(*sql.DB)
		exerciseRemoteRetention(t, log, func(n *int, topic *string) error {
			return db.QueryRowContext(t.Context(), "SELECT count(*),min(topic) FROM grail_cable_topics").Scan(n, topic)
		})
	})
}

func exerciseRemoteRetention(t *testing.T, log interface {
	cable.Reader
	actioncable.Broadcaster
	Trim(context.Context, time.Time, int) (int64, error)
}, heads func(*int, *string) error) {
	ctx := t.Context()
	const sessions = 256
	disconnect := func(i int) {
		t.Helper()
		id := actioncable.RemoteID(fmt.Sprintf("session/%d", i))
		if err := id.Disconnect(ctx, log, false); err != nil {
			t.Fatal(err)
		}
	}
	disconnect(0)
	var n int
	var topic string
	if err := heads(&n, &topic); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for i := 1; i < sessions; i++ {
		disconnect(i)
	}
	cutoff := time.Now().Add(time.Hour)
	for left := int64(sessions); left > 0; {
		trimmed, err := log.Trim(ctx, cutoff, 17)
		if err != nil || trimmed != min(left, 17) {
			t.Fatal(left, trimmed, err)
		}
		left -= trimmed
	}
	var first string
	if err := heads(&n, &first); err != nil || n != sessions {
		t.Error(n, err)
	}
	if _, err := log.Read(ctx, topic, 0, 1); !errors.Is(err, cable.ErrGap) {
		t.Errorf("expired cursor: %v", err)
	}
	// A socket already caught up before trimming must see the next command.
	disconnect(0)
	messages, err := log.Read(ctx, topic, 1, 1)
	if err != nil || len(messages) != 1 || messages[0].Position != 2 {
		t.Fatalf("resume after 1: %v, %v", messages, err)
	}
}
