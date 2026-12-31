package cable_test

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cable"
	cablepg "github.com/mbriggs/grail/cable/pg"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func TestPostgresLog(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	exercise(t, cable.Log{DB: pg.Wrap(db)})
}

func TestPostgresCommitOrdering(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	hub := new(cablepg.Listener)
	done := make(chan struct{})
	go func() { defer close(done); hub.Listen(ctx, db.Config().ConnConfig) }()
	defer func() { cancel(); <-done }()
	select {
	case <-hub.Ready():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	log := cable.Log{DB: pg.Wrap(db)}
	stream := &cable.Listener{Source: log, Hub: &hub.Hub, PollInterval: time.Hour}
	sub, err := stream.Subscribe(ctx, "room")
	check(t, err)
	defer sub.Close()
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = (cable.Log{DB: pg.Wrap(tx)}).Broadcast(ctx, "room", []byte("first"))
	check(t, err)
	if n, headErr := log.Head(ctx, "room"); headErr != nil || n != 0 {
		t.Fatal(n, headErr)
	}
	// A different topic must remain writable even while the first is locked.
	if n, broadcastErr := log.Broadcast(ctx, "another", nil); n != 1 || broadcastErr != nil {
		t.Fatal(n, broadcastErr)
	}
	contender, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, contender)
	_, err = contender.Exec(ctx, "SET LOCAL lock_timeout='50ms'")
	check(t, err)
	if _, err := (cable.Log{DB: pg.Wrap(contender)}).Broadcast(ctx, "room", nil); err == nil {
		t.Fatal("overtook uncommitted position")
	}
	check(t, contender.Rollback(ctx))
	result := make(chan error, 1)
	go func() {
		msg, err := sub.Next(ctx)
		if err == nil && (msg.Position != 1 || string(msg.Payload) != "first") {
			err = errors.New("unexpected message")
		}
		result <- err
	}()
	check(t, tx.Commit(ctx))
	check(t, <-result)
	if n, err := log.Broadcast(ctx, "room", nil); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestConcurrentBatches(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	log := cable.Log{DB: pg.Wrap(db)}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	results := make(chan error, 12)
	for i := range byte(12) {
		go func() {
			a, b := "a", "b"
			if i%2 == 0 {
				a, b = b, a
			}
			results <- log.BroadcastBatch(ctx, []cable.Broadcast{
				{Topic: a, Payload: []byte{i, 1}},
				{Topic: b, Payload: []byte{i, 1}},
				{Topic: a, Payload: []byte{i, 2}},
				{Topic: b, Payload: []byte{i, 2}},
			})
		}()
	}
	for range 12 {
		check(t, <-results)
	}
	for _, topic := range []string{"a", "b"} {
		messages, err := log.Read(ctx, topic, 0, 50)
		check(t, err)
		if len(messages) != 24 {
			t.Fatal(len(messages))
		}
		for i := 0; i < 24; i += 2 {
			first, second := messages[i], messages[i+1]
			if first.Payload[0] != second.Payload[0] || first.Payload[1] != 1 || second.Payload[1] != 2 || first.Position != int64(i+1) || second.Position != int64(i+2) {
				t.Fatal(first, second)
			}
		}
	}
}

// Observe the first empty snapshot without relying on sleeps. Embedding a
// native source must still honor the wrapper's Read method.
type snapshotReader struct {
	cable.Log
	empty chan struct{}
}

func TestSharedPostgresNotification(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	hub := new(cablepg.Listener)
	stopped := make(chan struct{})
	go func() { defer close(stopped); hub.Listen(ctx, db.Config().ConnConfig) }()
	defer func() { cancel(); <-stopped }()
	select {
	case <-hub.Ready():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	p := &snapshotReader{Log: cable.Log{DB: pg.Wrap(db)}, empty: make(chan struct{}, 1)}
	l := &cable.Listener{Source: p, Hub: &hub.Hub, PollInterval: time.Hour}
	sub, err := l.Subscribe(ctx, "room")
	check(t, err)
	defer sub.Close()
	done := make(chan error, 1)
	go func() {
		m, nextErr := sub.Next(ctx)
		if nextErr == nil && (m.Position != 1 || string(m.Payload) != "hello") {
			nextErr = errors.New("unexpected delivery")
		}
		done <- nextErr
	}()
	select {
	case <-p.empty:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err = p.Broadcast(ctx, "room", []byte("hello"))
	check(t, err)
	check(t, <-done)
}

func TestSQLBroadcast(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	log := cable.Log{DB: pg.Wrap(db)}
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	var pos int64
	check(t, tx.QueryRow(ctx, "SELECT grail_cable.broadcast('stream', null)").Scan(&pos))
	if pos != 1 {
		t.Fatal(pos)
	}
	n, err := log.Head(ctx, "stream")
	check(t, err)
	if n != 0 {
		t.Fatal("uncommitted broadcast visible")
	}
	check(t, tx.Rollback(ctx))
	n, err = log.Broadcast(ctx, "stream", []byte("go"))
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	check(t, db.QueryRow(ctx, "SELECT grail_cable.broadcast('stream',convert_to('sql','UTF8'))").Scan(&pos))
	messages, err := log.Read(ctx, "stream", 0, 4)
	check(t, err)
	if pos != 2 || len(messages) != 2 || string(messages[0].Payload) != "go" || string(messages[1].Payload) != "sql" {
		t.Fatal(pos, messages)
	}
	for _, topic := range []any{nil, "", string(bytes.Repeat([]byte("é"), 513))} {
		if _, err := db.Exec(ctx, "SELECT grail_cable.broadcast($1,null)", topic); err == nil {
			t.Fatal("accepted invalid topic", topic)
		}
	}
}

func TestPostgresTrimBoundary(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cable.Migrations())
	ctx := t.Context()
	log := cable.Log{DB: pg.Wrap(db)}
	check(t, log.BroadcastBatch(ctx, expiryBatch))
	var at time.Time
	check(t, db.QueryRow(ctx, "SELECT min(created_at) FROM grail_cable.messages").Scan(&at))
	trimBoundary(t, log, at)
	check(t, log.BroadcastBatch(ctx, expiryBatch[:2]))
	_, err := db.Exec(ctx, "UPDATE grail_cable.messages SET created_at=to_timestamp(1700000000) - CASE WHEN topic='expiry' THEN interval '1 microsecond' ELSE interval '0' END")
	check(t, err)
	trimTicks(t, time.Microsecond, cable.Log{DB: pg.Wrap(frozenPostgres{db})}.TrimOlderThan)
	_, err = db.Exec(ctx, "DELETE FROM grail_cable.messages")
	check(t, err)
	trimAge(t, log, func() error {
		_, err := db.Exec(ctx, "UPDATE grail_cable.messages SET created_at=statement_timestamp()-interval '48 hours'")
		return err
	})
}

func TestPostgresBatchClockAfterLocks(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cable.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	holder, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, holder)
	// The first topic can advance immediately. The last one must wait.
	_, err = (cable.Log{DB: pg.Wrap(holder)}).Broadcast(ctx, "other", nil)
	check(t, err)
	writer, err := db.Acquire(ctx)
	check(t, err)
	pid := writer.Conn().PgConn().PID()
	done := make(chan error, 1)
	go func() {
		defer writer.Release()
		done <- (cable.Log{DB: pg.Wrap(writer)}).BroadcastBatch(ctx, expiryBatch)
	}()
	testdb.WaitForBlock(t, ctx, holder, pid, done)
	var beforeRelease time.Time
	check(t, holder.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&beforeRelease))
	check(t, holder.Rollback(ctx))
	check(t, <-done)
	var at time.Time
	check(t, db.QueryRow(ctx, "SELECT min(created_at) FROM grail_cable.messages").Scan(&at))
	if at.Before(beforeRelease) {
		t.Fatalf("batch dated %v while still blocked at %v", at, beforeRelease)
	}
	trimBoundary(t, cable.Log{DB: pg.Wrap(db)}, at)
}

func (p *snapshotReader) Read(ctx context.Context, topic string, after int64, limit int) ([]cable.Message, error) {
	messages, err := p.Log.Read(ctx, topic, after, limit)
	if len(messages) == 0 && err == nil {
		select {
		case p.empty <- struct{}{}:
		default:
		}
	}
	return messages, err
}

type invalidDialect struct{ record.DB }

func (invalidDialect) Dialect() arel.Dialect { return arel.Dialect(255) }

// Unknown dialect calls must fail before executing any statement.
func TestLogDialect(t *testing.T) {
	ctx := t.Context()
	sqliteDB := sqlite.Wrap(nil)

	log := cable.Log{DB: invalidDialect{}}
	_, err := log.Broadcast(ctx, "topic", nil)
	if !errors.Is(err, record.ErrDialectMismatch) {
		t.Fatal(err)
	}
	_, err = log.Head(ctx, "topic")
	if !errors.Is(err, record.ErrDialectMismatch) {
		t.Fatal(err)
	}
	_, err = log.Read(ctx, "topic", 0, 1)
	if !errors.Is(err, record.ErrDialectMismatch) {
		t.Fatal(err)
	}
	if err = log.BroadcastBatch(ctx, []cable.Broadcast{{Topic: "topic"}}); !errors.Is(err, record.ErrDialectMismatch) {
		t.Fatal(err)
	}
	_, err = log.Trim(ctx, time.Now(), 1)
	if !errors.Is(err, record.ErrDialectMismatch) {
		t.Fatal(err)
	}
	if err := cablepg.Publish(ctx, sqliteDB, "topic"); !errors.Is(err, record.ErrDialectMismatch) {
		t.Fatal(err)
	}
}

// The guide promises a deadlock that can be retried, and an order that avoids it.
func TestTopicOrder(t *testing.T) {
	t.Parallel()
	pool := testdb.Postgres(t, cable.Migrations())
	db := pg.Wrap(pool)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Each transaction sends its first message before either sends its second.
	run := func(meet bool, orders ...[]string) []error {
		var first sync.WaitGroup
		first.Add(len(orders))
		results := make(chan error, len(orders))
		for _, topics := range orders {
			go func() {
				results <- db.Transaction(ctx, func(tx record.Tx) error {
					for i, topic := range topics {
						if _, err := (cable.Log{DB: tx}).Broadcast(ctx, topic, []byte("changed")); err != nil {
							return err
						}
						if i == 0 && meet {
							first.Done()
							first.Wait()
						}
					}
					return nil
				})
			}()
		}
		var failed []error
		for range orders {
			if err := <-results; err != nil {
				failed = append(failed, err)
			}
		}
		return failed
	}
	if failed := run(true, []string{"a", "b"}, []string{"b", "a"}); len(failed) != 1 || !record.IsRetryable(failed[0]) {
		t.Error("opposite orders:", failed)
	}
	if failed := run(false, []string{"a", "b"}, []string{"a", "b"}); len(failed) != 0 {
		t.Error("one order:", failed)
	}
}
