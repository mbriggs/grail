package cable

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// Run one sweep synchronously to count statements without timing the poller.
func idleCursors(source Reader, n int, after int64) (*Listener, []*poll) {
	l := (Stream{Source: source}).Shared()
	due := make([]*poll, n)
	for i := range n {
		c := cursor{topic: fmt.Sprintf("room:\"%04d\"/茶", i), after: after}
		p := &poll{cursor: c, done: make(chan struct{}), readers: 1}
		l.waiting[c] = p
		l.ready[p] = struct{}{}
		due[i] = p
	}
	return l, due
}

func checkIdleSQLite(t *testing.T) {
	db := testdb.SQLite(t, SQLiteMigrations())
	reader, count := testdb.SQLiteQueries(t, db)
	writer := SQLite{DB: sqlite.Wrap(db)}
	log := SQLite{DB: sqlite.Wrap(reader)}
	l, due := idleCursors(&log, 1000, 0)
	l.sweep(slices.Clone(due))
	if got := count(); got != 1 || len(l.waiting) != 1000 || len(l.ready) != 0 {
		t.Fatalf("idle statements=%d waiting=%d ready=%d", got, len(l.waiting), len(l.ready))
	}

	// A separate writer has no access to this listener's hub. Fetch only
	// changed topics, keeping the 64-cursor cap on payloads.
	batch := make([]Broadcast, 65)
	for i := range batch {
		batch[i] = Broadcast{Topic: due[i].topic, Payload: []byte("remote")}
	}
	if err := writer.BroadcastBatch(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	l.sweep(slices.Clone(due))
	if got := count(); got != 3 || len(l.waiting) != 935 {
		t.Fatalf("busy statements=%d waiting=%d", got, len(l.waiting))
	}
	for _, p := range due[:65] {
		if p.result.err != nil || len(p.result.messages) != 1 || string(p.result.messages[0].Payload) != "remote" {
			t.Fatal(p.topic, p.result)
		}
	}

	if _, err := writer.Trim(t.Context(), time.Now().Add(time.Hour), 100); err != nil {
		t.Fatal(err)
	}
	l, due = idleCursors(log, 1025, 0)
	// Three cursors share one topic. A current cursor waits while an
	// expired one and one ahead of the head each report a gap.
	for i, after := range []int64{1, math.MaxInt64} {
		c := cursor{topic: due[0].topic, after: after}
		p := &poll{cursor: c, done: make(chan struct{}), readers: 1}
		l.waiting[c] = p
		due = slices.Insert(due, i+1, p)
	}
	l.sweep(slices.Clone(due))
	if !errors.Is(due[0].result.err, ErrGap) || !errors.Is(due[2].result.err, ErrGap) || l.waiting[due[1].cursor] == nil {
		t.Fatal("lost independent gaps or current cursor")
	}
	if _, err := db.ExecContext(t.Context(), "DROP TABLE grail_cable_topics"); err != nil {
		t.Fatal(err)
	}
	l, due = idleCursors(log, 100, 0)
	l.sweep(slices.Clone(due))
	if len(l.waiting) != 0 || due[0].result.err == nil || due[99].result.err == nil {
		t.Fatal("failed head query left readers waiting")
	}
}

type sweepDB struct {
	*sql.DB
	before func(context.Context)
}

func (db *sweepDB) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	db.before(ctx)
	return db.DB.QueryContext(ctx, q, args...)
}

func checkSQLiteWakeDuringSweep(t *testing.T) {
	db := &sweepDB{DB: testdb.SQLite(t, SQLiteMigrations())}
	log := SQLite{DB: sqlite.Wrap(db)}
	encrypted := log.Encrypted(encryption(t, make([]byte, 32)))
	l, due := idleCursors(&encrypted, 100, 0)
	db.before = func(context.Context) {
		l.notify(due[7])
		l.cancelWait(due[0].cursor, due[0])
	}
	l.sweep(slices.Clone(due))
	if _, ok := l.ready[due[7]]; !ok || len(l.ready) != 1 || len(l.waiting) != 99 {
		t.Fatal("lost a wakeup during an empty snapshot")
	}

	l, due = idleCursors(encrypted, 100, 0)
	var canceled bool
	db.before = func(ctx context.Context) {
		for _, p := range due {
			l.cancelWait(p.cursor, p)
		}
		canceled = ctx.Err() != nil
	}
	l.sweep(slices.Clone(due))
	if !canceled || len(l.waiting) != 0 {
		t.Fatal("last cancellation did not stop the head query")
	}

	// An invalid encryption setup must fail even when all topics are empty.
	l, due = idleCursors(log.Encrypted(Encryption{}), 100, 0)
	l.sweep(slices.Clone(due))
	if !errors.Is(due[0].result.err, ErrEncryption) || len(l.waiting) != 0 {
		t.Fatal("skipped invalid encryption", due[0].result.err)
	}
}

func BenchmarkSQLiteSweep(b *testing.B) {
	db := testdb.SQLite(b, SQLiteMigrations())
	reader, count := testdb.SQLiteQueries(b, db)
	l, due := idleCursors(SQLite{DB: sqlite.Wrap(reader)}, 1000, 1)
	batch := make([]Broadcast, len(due))
	for i, p := range due {
		batch[i] = Broadcast{Topic: p.topic}
	}
	if err := (SQLite{DB: sqlite.Wrap(db)}).BroadcastBatch(b.Context(), batch); err != nil {
		b.Fatal(err)
	}
	run := func(b *testing.B, sweep func([]*poll)) {
		count()
		for b.Loop() {
			sweep(due)
			if len(l.waiting) != len(due) {
				b.Fatal("unexpected delivery")
			}
		}
		b.ReportMetric(float64(count())/float64(b.N), "queries/sweep")
	}
	b.Run("payloads", func(b *testing.B) {
		run(b, func(due []*poll) {
			for page := range slices.Chunk(due, 64) {
				l.query(page)
			}
		})
	})
	b.Run("heads", func(b *testing.B) { run(b, l.sweep) })
}
