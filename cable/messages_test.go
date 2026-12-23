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
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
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
	stream := &cable.Listener{Source: db, PollInterval: 5 * time.Millisecond, BatchSize: 2}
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
	_, err = (cable.Log{DB: sqlite.Wrap(tx)}).Broadcast(t.Context(), "café '🍵", nil)
	check(t, err)
	check(t, tx.Rollback())
	exercise(t, cable.Log{DB: sqlite.Wrap(db)})
	check(t, db.Close())
	check(t, r.Rollback(t.Context(), 1))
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
	sub, err := (&cable.Listener{Source: b}).Resume("k", 0)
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

// Go's SQLite driver defaults to 32766 bind slots. Force a failure on
// the last insert after crossing that limit, then replay the same batch.
// Inserts follow topic order, so the rejected topic sorts after the others.
func TestSQLiteLargeBroadcast(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "batch.sqlite3")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}
	check(t, r.Migrate(ctx))
	db, err := sql.Open("sqlite", path)
	check(t, err)
	defer testcases.Close(t, db)
	log := cable.Log{DB: sqlite.Wrap(db)}
	const last = "zz-last"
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
	batch = append(batch, cable.Broadcast{Topic: last}) //nolint:makezero // Fill every entry before appending the rejected broadcast.
	// Reject only after the old message and the whole ordinary batch are written.
	_, err = db.ExecContext(ctx, `CREATE TRIGGER reject_last BEFORE INSERT ON grail_cable_messages
 WHEN NEW.topic='zz-last' AND (SELECT count(*) FROM grail_cable_messages)=16386 BEGIN SELECT RAISE(ABORT,'last insert rejected'); END`)
	check(t, err)
	if broadcastBatchErr := log.BroadcastBatch(ctx, batch); broadcastBatchErr == nil || !strings.Contains(broadcastBatchErr.Error(), "last insert rejected") {
		t.Fatalf("expected failure on last insert, got %v", broadcastBatchErr)
	}
	for key, n := range map[string]int64{topic: 1, "other": 0, last: 0} {
		if got, headErr := log.Head(ctx, key); headErr != nil || got != n {
			t.Fatalf("head %q = %d, want %d: %v", key, got, n, headErr)
		}
	}
	_, err = db.ExecContext(ctx, "DROP TRIGGER reject_last")
	check(t, err)
	check(t, log.BroadcastBatch(ctx, batch))
	want[last] = [][]byte{nil}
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
	log := cable.Log{DB: sqlite.Wrap(nil)}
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
	log := cable.Log{DB: sqlite.Wrap(db)}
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
			log := cable.Log{DB: sqlite.Wrap(tx)}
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

func TestSQLiteTrimBoundary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "cable.sqlite3")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}
	check(t, r.Migrate(ctx))
	db, err := sql.Open("sqlite", path)
	check(t, err)
	defer testcases.Close(t, db)
	log := cable.Log{DB: sqlite.Wrap(db)}
	check(t, log.BroadcastBatch(ctx, expiryBatch))
	t.Run("idle with active writer", func(t *testing.T) {
		tx, beginTxErr := db.BeginTx(ctx, nil)
		check(t, beginTxErr)
		defer testcases.Rollback(t, tx)
		_, broadcastErr := (cable.Log{DB: sqlite.Wrap(tx)}).Broadcast(ctx, "fresh", nil)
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
	trimTicks(t, time.Millisecond, cable.Log{DB: sqlite.Wrap(frozenSQLite{db})}.TrimOlderThan)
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
			log := cable.Log{DB: sqlite.Wrap(db)}
			check(t, log.BroadcastBatch(ctx, batch))
			var count, topics, stamps int
			check(t, db.QueryRowContext(ctx, "SELECT count(*),count(DISTINCT topic),count(DISTINCT created_at) FROM grail_cable_messages").Scan(&count, &topics, &stamps))
			if count != size || topics != 3 || stamps != 1 {
				t.Fatalf("%d rows, %d topics, %d timestamps", count, topics, stamps)
			}
		})
	}
}
