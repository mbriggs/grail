package cable_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	_ "modernc.org/sqlite"
)

type logStore interface {
	cable.Reader
	BroadcastBatch(context.Context, []cable.Broadcast) error
	Broadcast(context.Context, string, []byte) (int64, error)
	Trim(context.Context, time.Time, int) (int64, error)
}

func exercise(t *testing.T, db logStore) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const topic = "café '🍵"
	send := func(topic string, body []byte, want int64) {
		t.Helper()
		n, err := db.Broadcast(ctx, topic, body)
		if err != nil || n != want {
			t.Fatal(n, want, err)
		}
	}
	if n, err := db.Head(ctx, topic); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	send(topic, []byte("old"), 1)
	stream := cable.Stream{Source: db, PollInterval: 5 * time.Millisecond, BatchSize: 2}
	sub, err := stream.Subscribe(ctx, topic)
	check(t, err)
	defer sub.Close()
	data := bytes.Repeat([]byte{0, 1, 255}, 10000)
	if broadcastBatchErr := db.BroadcastBatch(ctx, []cable.Broadcast{{Topic: topic}, {Topic: ""}}); broadcastBatchErr == nil {
		t.Fatal("accepted invalid batch")
	}
	check(t, db.BroadcastBatch(ctx, []cable.Broadcast{
		{Topic: topic, Payload: data},
		{Topic: "other", Payload: []byte("no")},
		{Topic: topic}, {Topic: topic, Payload: data},
	}))
	if n, headErr := db.Head(ctx, "other"); headErr != nil || n != 1 {
		t.Fatal(n, headErr)
	}
	for i, want := range [][]byte{data, nil, data} {
		msg, nextErr := sub.Next(ctx)
		if nextErr != nil || msg.Position != int64(i+2) || !bytes.Equal(msg.Payload, want) {
			t.Fatal(msg.Position, len(msg.Payload), nextErr)
		}
	}
	resume, err := stream.Resume(topic, 2)
	check(t, err)
	defer resume.Close()
	if msg, err := resume.Next(ctx); err != nil || msg.Position != 3 {
		t.Fatal(msg.Position, err)
	}
	if _, err := db.Read(ctx, topic, 5, 2); !errors.Is(err, cable.ErrGap) {
		t.Fatal(err)
	}
	if n, err := db.Trim(ctx, time.Now().Add(-time.Hour), 2); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := db.Trim(ctx, time.Now().Add(time.Hour), 2); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := db.Trim(ctx, time.Now().Add(time.Hour), 10); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if _, err := db.Read(ctx, topic, 3, 2); !errors.Is(err, cable.ErrGap) {
		t.Fatal("trimmed head", err)
	}
	send(topic, []byte("new"), 5)
	if _, err := db.Read(ctx, topic, 0, 2); !errors.Is(err, cable.ErrGap) {
		t.Fatal("missing prefix", err)
	}
	if msg, err := sub.Next(ctx); err != nil || msg.Position != 5 {
		t.Fatal(msg.Position, err)
	}
	sub.Close()
	if _, err := sub.Next(ctx); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func TestSQLiteLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cable.sqlite3")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}
	check(t, r.Migrate(t.Context()))
	db, err := sql.Open("sqlite", path)
	check(t, err)
	defer testcases.Close(t, db)
	tx, err := db.BeginTx(t.Context(), nil)
	check(t, err)
	_, err = (cable.SQLite{DB: tx}).Broadcast(t.Context(), "café '🍵", nil)
	check(t, err)
	check(t, tx.Rollback())
	exercise(t, cable.SQLite{DB: db})
	check(t, db.Close())
	check(t, r.Rollback(t.Context(), 1))
}

func TestPostgresLog(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	exercise(t, cable.Postgres{DB: db})
}

func TestPostgresCommitOrdering(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	hub := new(cable.Hub)
	done := make(chan struct{})
	go func() { defer close(done); hub.Listen(ctx, db.Config().ConnConfig) }()
	defer func() { cancel(); <-done }()
	select {
	case <-hub.Ready():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	log := cable.Postgres{DB: db}
	stream := cable.Stream{Source: log, Hub: hub, PollInterval: time.Hour}
	sub, err := stream.Subscribe(ctx, "room")
	check(t, err)
	defer sub.Close()
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = (cable.Postgres{DB: tx}).Broadcast(ctx, "room", []byte("first"))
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
	if _, err := (cable.Postgres{DB: contender}).Broadcast(ctx, "room", nil); err == nil {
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

type blockingReader struct {
	started chan struct{}
	cable.Reader
}

func (b blockingReader) Read(ctx context.Context, _ string, _ int64, _ int) ([]cable.Message, error) {
	close(b.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestCloseDuringRead(t *testing.T) {
	b := blockingReader{started: make(chan struct{})}
	sub, err := (cable.Stream{Source: b}).Resume("k", 0)
	check(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := sub.Next(ctx); done <- err }()
	select {
	case <-b.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	sub.Close()
	if err := <-done; !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func TestConcurrentBatches(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	log := cable.Postgres{DB: db}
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
	cable.Postgres
	empty chan struct{}
}

func (p *snapshotReader) Read(ctx context.Context, topic string, after int64, limit int) ([]cable.Message, error) {
	messages, err := p.Postgres.Read(ctx, topic, after, limit)
	if len(messages) == 0 && err == nil {
		select {
		case p.empty <- struct{}{}:
		default:
		}
	}
	return messages, err
}

func TestSharedPostgresNotification(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	hub := new(cable.Hub)
	stopped := make(chan struct{})
	go func() { defer close(stopped); hub.Listen(ctx, db.Config().ConnConfig) }()
	defer func() { cancel(); <-stopped }()
	select {
	case <-hub.Ready():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	p := &snapshotReader{Postgres: cable.Postgres{DB: db}, empty: make(chan struct{}, 1)}
	l := (cable.Stream{Source: p, Hub: hub, PollInterval: time.Hour}).Shared()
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
	log := cable.Postgres{DB: db}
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

// Go's SQLite driver defaults to 32766 bind slots. Force a failure on
// the last insert after crossing that limit, then replay the same batch.
func TestSQLiteLargeBroadcast(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "batch.sqlite3")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}
	check(t, r.Migrate(ctx))
	db, err := sql.Open("sqlite", path)
	check(t, err)
	defer testcases.Close(t, db)
	log := cable.SQLite{DB: db}
	const topic = "café '🍵\n\""
	_, err = log.Broadcast(ctx, topic, []byte("old"))
	check(t, err)
	batch := make([]cable.Broadcast, 16385)
	want := map[string][][]byte{topic: {[]byte("old")}}
	for i := range batch {
		key := topic
		if i%3 == 0 {
			key = "other"
		}
		var payload []byte
		if i%4 != 0 {
			payload = []byte{0, 255, byte(i >> 8), byte(i)}
		}
		batch[i] = cable.Broadcast{Topic: key, Payload: payload}
		want[key] = append(want[key], payload)
	}
	batch = append(batch, cable.Broadcast{Topic: "last"}) //nolint:makezero // Fill every entry before appending the rejected broadcast.
	_, err = db.ExecContext(ctx, `CREATE TRIGGER reject_last BEFORE INSERT ON grail_cable_messages
 WHEN NEW.topic='last' BEGIN SELECT RAISE(ABORT,'last insert rejected'); END`)
	check(t, err)
	if broadcastBatchErr := log.BroadcastBatch(ctx, batch); broadcastBatchErr == nil || !strings.Contains(broadcastBatchErr.Error(), "last insert rejected") {
		t.Fatalf("expected failure on last insert, got %v", broadcastBatchErr)
	}
	for key, n := range map[string]int64{topic: 1, "other": 0, "last": 0} {
		if got, headErr := log.Head(ctx, key); headErr != nil || got != n {
			t.Fatalf("head %q = %d, want %d: %v", key, got, n, headErr)
		}
	}
	_, err = db.ExecContext(ctx, "DROP TRIGGER reject_last")
	check(t, err)
	check(t, log.BroadcastBatch(ctx, batch))
	want["last"] = [][]byte{nil}
	for key, expected := range want {
		got, err := log.Read(ctx, key, 0, len(batch))
		check(t, err)
		if len(got) != len(expected) {
			t.Fatalf("topic %q has %d messages, want %d", key, len(got), len(expected))
		}
		for i, m := range got {
			if m.Position != int64(i+1) || !bytes.Equal(m.Payload, expected[i]) {
				t.Fatalf("topic %q message %d = %v", key, i, m)
			}
		}
	}
}

func TestSQLitePackedInputLimit(t *testing.T) {
	// Repeated slices can exceed the largest possible SQLite BLOB long
	// before the caller needs gigabytes of memory.
	payload := make([]byte, 128<<10)
	batch := make([]cable.Broadcast, 16384)
	for i := range batch {
		batch[i] = cable.Broadcast{Topic: "large", Payload: payload}
	}
	log := cable.SQLite{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := log.BroadcastBatch(ctx, batch); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := log.BroadcastBatch(t.Context(), batch); err == nil {
		t.Fatal("accepted two GiB of payloads")
	}
}

func TestSQLiteEmptyPayloads(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "empty.sqlite3")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}
	check(t, r.Migrate(ctx))
	db, err := sql.Open("sqlite", path)
	check(t, err)
	defer testcases.Close(t, db)
	log := cable.SQLite{DB: db}
	for _, size := range []int{1024, 1025} {
		batch := make([]cable.Broadcast, size)
		for i := range batch {
			batch[i].Topic = "empty"
		}
		check(t, log.BroadcastBatch(ctx, batch))
	}
	var n int
	check(t, db.QueryRowContext(ctx, "SELECT count(*) FROM grail_cable_messages WHERE payload=x''").Scan(&n))
	if n != 2049 {
		t.Fatalf("got %d empty blobs", n)
	}
}

func BenchmarkSQLiteBroadcastBatch(b *testing.B) {
	ctx := b.Context()
	path := filepath.Join(b.TempDir(), "batch.sqlite3")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}
	if err := r.Migrate(ctx); err != nil {
		b.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		b.Fatal(err)
	}
	defer testcases.Close(b, db)
	for _, size := range []int{4, 256, 4096} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			batch := make([]cable.Broadcast, size)
			for i := range batch {
				batch[i] = cable.Broadcast{Topic: strconv.Itoa(i % 8), Payload: bytes.Repeat([]byte{0xff}, 128)}
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				b.Fatal(err)
			}
			defer testcases.Rollback(b, tx)
			log := cable.SQLite{DB: tx}
			b.ReportAllocs()
			for b.Loop() {
				if err := log.BroadcastBatch(ctx, batch); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// SolidCable::Message.broadcast_batch samples the clock once across topics.
// One nanosecond past the earliest timestamp must include the entire batch.
var expiryBatch = []cable.Broadcast{{Topic: "expiry"}, {Topic: "other"}, {Topic: "expiry"}}

func trimBoundary(t *testing.T, log logStore, at time.Time) {
	t.Helper()
	ctx := t.Context()
	for _, delta := range []time.Duration{-1, 0, 1} {
		n, err := log.Trim(ctx, at.Add(delta), len(expiryBatch))
		check(t, err)
		var want int64
		if delta > 0 {
			want = int64(len(expiryBatch))
		}
		if n != want {
			t.Fatalf("cutoff %v relative to %v deleted %d", delta, at, n)
		}
	}
}

// Freeze only the database clock in the production DELETE. A message one
// tick old qualifies for a retention of tick-1ns but not tick or tick+1ns.
type frozenPostgres struct{ *pgxpool.Pool }

func (db frozenPostgres) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	return db.Pool.Exec(ctx, strings.Replace(query, "statement_timestamp()", "to_timestamp(1700000000)", 1), args...)
}

type frozenSQLite struct{ *sql.DB }

func (db frozenSQLite) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return db.DB.ExecContext(ctx, strings.Replace(query, "unixepoch('subsec')", "1700000000.0", 1), args...)
}

func trimTicks(t *testing.T, tick time.Duration, trim func(context.Context, time.Duration, int) (int64, error)) {
	t.Helper()
	for _, age := range []time.Duration{tick + 1, tick, tick - 1, 1} {
		n, err := trim(t.Context(), age, 3)
		check(t, err)
		var want int64
		if age == tick-1 {
			want = 1
		}
		if n != want {
			t.Fatalf("retention %v at resolution %v deleted %d, want %d", age, tick, n, want)
		}
	}
}

func TestPostgresTrimBoundary(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cable.Migrations())
	ctx := t.Context()
	log := cable.Postgres{DB: db}
	check(t, log.BroadcastBatch(ctx, expiryBatch))
	var at time.Time
	check(t, db.QueryRow(ctx, "SELECT min(created_at) FROM grail_cable.messages").Scan(&at))
	trimBoundary(t, log, at)
	check(t, log.BroadcastBatch(ctx, expiryBatch[:2]))
	_, err := db.Exec(ctx, "UPDATE grail_cable.messages SET created_at=to_timestamp(1700000000) - CASE WHEN topic='expiry' THEN interval '1 microsecond' ELSE interval '0' END")
	check(t, err)
	trimTicks(t, time.Microsecond, cable.Postgres{DB: frozenPostgres{db}}.TrimOlderThan)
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
	_, err = (cable.Postgres{DB: holder}).Broadcast(ctx, "other", nil)
	check(t, err)
	writer, err := db.Acquire(ctx)
	check(t, err)
	pid := writer.Conn().PgConn().PID()
	done := make(chan error, 1)
	go func() {
		defer writer.Release()
		done <- (cable.Postgres{DB: writer}).BroadcastBatch(ctx, expiryBatch)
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
	trimBoundary(t, cable.Postgres{DB: db}, at)
}

func TestSQLiteTrimBoundary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "cable.sqlite3")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}
	check(t, r.Migrate(ctx))
	db, err := sql.Open("sqlite", path)
	check(t, err)
	defer testcases.Close(t, db)
	log := cable.SQLite{DB: db}
	check(t, log.BroadcastBatch(ctx, expiryBatch))
	t.Run("idle with active writer", func(t *testing.T) {
		tx, beginTxErr := db.BeginTx(ctx, nil)
		check(t, beginTxErr)
		defer testcases.Rollback(t, tx)
		_, broadcastErr := (cable.SQLite{DB: tx}).Broadcast(ctx, "fresh", nil)
		check(t, broadcastErr)
		if n, trimOlderThanErr := log.TrimOlderThan(ctx, 24*time.Hour, 500); trimOlderThanErr != nil || n != 0 {
			t.Fatalf("idle sweep removed %d rows: %v", n, trimOlderThanErr)
		}
	})
	var ms int64
	check(t, db.QueryRowContext(ctx, "SELECT cast(round(min(created_at)*1000) AS INTEGER) FROM grail_cable_messages").Scan(&ms))
	trimBoundary(t, log, time.UnixMilli(ms))
	check(t, log.BroadcastBatch(ctx, expiryBatch[:2]))
	_, err = db.ExecContext(ctx, "UPDATE grail_cable_messages SET created_at=CASE WHEN topic='expiry' THEN 1699999999.999 ELSE 1700000000 END")
	check(t, err)
	trimTicks(t, time.Millisecond, cable.SQLite{DB: frozenSQLite{db}}.TrimOlderThan)
	_, err = db.ExecContext(ctx, "DELETE FROM grail_cable_messages")
	check(t, err)
	trimAge(t, log, func() error {
		_, err := db.ExecContext(ctx, "UPDATE grail_cable_messages SET created_at=unixepoch('subsec')-172800")
		return err
	})
}

// Make clock selection observable even when the database runs locally
// and agrees with the worker's wall clock.
type databaseClockLog struct{ cable.EncryptedLog }

func (databaseClockLog) Trim(context.Context, time.Time, int) (int64, error) {
	return 0, errors.New("writer used its own clock")
}

// Solid Cable's TrimJob removes two of four old messages. Finish the
// second page through the writer and resume just before its fresh message.
func trimAge(t *testing.T, store interface {
	Encrypted(cable.Encryption) cable.EncryptedLog
}, expire func() error) {
	t.Helper()
	ctx := t.Context()
	e, err := cable.NewEncryption(bytes.Repeat([]byte{1}, 32))
	check(t, err)
	log := store.Encrypted(e)
	for range 4 {
		_, broadcastErr := log.Broadcast(ctx, "retained", nil)
		check(t, broadcastErr)
	}
	check(t, expire())
	if _, trimOlderThanErr := log.TrimOlderThan(ctx, 0, 2); trimOlderThanErr == nil {
		t.Fatal("accepted zero retention")
	}
	const age = 24 * time.Hour
	if n, trimOlderThanErr := log.TrimOlderThan(ctx, age, 2); trimOlderThanErr != nil || n != 2 {
		t.Fatal("first trim page", n, trimOlderThanErr)
	}
	remaining, err := log.Read(ctx, "retained", 2, 2)
	if err != nil || len(remaining) != 2 {
		t.Fatal("partial trim must retain the suffix", remaining, err)
	}
	w, err := cable.NewWriter(databaseClockLog{log}, cable.WriterOptions{Retention: age, TrimBatch: 2})
	check(t, err)
	check(t, w.Enqueue("retained", []byte("fresh")))
	check(t, w.Close(ctx))
	if n, trimOlderThanErr := log.TrimOlderThan(ctx, age, 2); trimOlderThanErr != nil || n != 0 {
		t.Fatal("writer left expired rows", n, trimOlderThanErr)
	}
	if _, readErr := log.Read(ctx, "retained", 3, 2); !errors.Is(readErr, cable.ErrGap) {
		t.Fatal("expected gap at position 4", readErr)
	}
	rows, err := log.Read(ctx, "retained", 4, 2)
	if err != nil || len(rows) != 1 || rows[0].Position != 5 || string(rows[0].Payload) != "fresh" {
		t.Fatal(rows, err)
	}
}

func TestSQLiteBatchTimestamp(t *testing.T) {
	for _, size := range []int{1024, 1025} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "batch.sqlite3")
			r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}
			check(t, r.Migrate(ctx))
			db, err := sql.Open("sqlite", path)
			check(t, err)
			defer testcases.Close(t, db)
			batch := make([]cable.Broadcast, size)
			for i := range batch {
				batch[i].Topic = strconv.Itoa(i % 3)
			}
			log := cable.SQLite{DB: db}
			check(t, log.BroadcastBatch(ctx, batch))
			var count, topics, stamps int
			check(t, db.QueryRowContext(ctx, "SELECT count(*),count(DISTINCT topic),count(DISTINCT created_at) FROM grail_cable_messages").Scan(&count, &topics, &stamps))
			if count != size || topics != 3 || stamps != 1 {
				t.Fatalf("%d rows, %d topics, %d timestamps", count, topics, stamps)
			}
		})
	}
}
