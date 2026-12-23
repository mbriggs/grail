package cable

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/sqlitetest"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestSQLiteHub(t *testing.T) {
	db := testdb.SQLite(t, SQLiteMigrations())
	var hub, other Hub
	ctx := t.Context()
	a, stopA := hub.Subscribe("a")
	defer stopA()
	b, stopB := hub.Subscribe("b")
	defer stopB()
	second, stop := other.Subscribe("a")
	defer stop()
	check := func(ch <-chan struct{}, want bool) {
		t.Helper()
		select {
		case <-ch:
			if !want {
				t.Fatal("unexpected wakeup")
			}
		default:
			if want {
				t.Fatal("missing wakeup")
			}
		}
	}
	abort := errors.New("abort")
	pool := sqlite.Wrap(db)
	save := func(tx record.Tx) error {
		spErr := tx.Transaction(ctx, func(sp record.Tx) error {
			if _, err := (Log{DB: sp, Hub: &hub}).Broadcast(ctx, "b", nil); err != nil {
				return err
			}
			return abort
		})
		if !errors.Is(spErr, abort) {
			return errors.New("expected savepoint rollback")
		}
		spErr = tx.Transaction(ctx, func(sp record.Tx) error {
			batch := []Broadcast{{Topic: "a"}, {Topic: "a"}}
			err := (Log{DB: sp, Hub: &hub}).BroadcastBatch(ctx, batch)
			batch[0].Topic, batch[1].Topic = "b", "b"
			return err
		})
		check(a, false)
		check(b, false)
		return spErr
	}
	if err := pool.Transaction(ctx, func(tx record.Tx) error {
		if err := save(tx); err != nil {
			return err
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	check(a, false)
	check(b, false)
	if err := pool.Transaction(ctx, save); err != nil {
		t.Fatal(err)
	}
	check(a, true)
	check(b, false)
	check(second, false)
	log := Log{DB: pool, Hub: &other}
	if pos, err := log.Broadcast(ctx, "a", nil); err != nil || pos != 3 {
		t.Fatal(pos, err)
	}
	check(second, true)
	check(a, false)
	if err := log.BroadcastBatch(ctx, []Broadcast{{Topic: "a"}, {Topic: ""}}); err == nil {
		t.Fatal("accepted missing topic")
	}
	check(second, false)
	raw, beginErr := db.BeginTx(ctx, nil)
	if beginErr != nil {
		t.Fatal(beginErr)
	}
	_, writeErr := (Log{DB: sqlite.Wrap(raw), Hub: &hub}).Broadcast(ctx, "a", nil)
	if rollback := raw.Rollback(); rollback != nil || writeErr != nil {
		t.Fatal(rollback, writeErr)
	}
	check(a, false)
	if _, err := db.ExecContext(ctx, "DROP TABLE grail_cable_messages"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Broadcast(ctx, "a", nil); err == nil {
		t.Fatal("published without a message table")
	}
	if err := log.BroadcastBatch(ctx, []Broadcast{{Topic: "a"}}); err == nil {
		t.Fatal("published a batch without a message table")
	}
	check(second, false)
}

// Watch an actual empty snapshot. A publication after that snapshot
// must wake the cursor even if the initial read has yet to return.
type idleSQLite struct {
	Reader
	idle chan struct{}
}

func (p idleSQLite) Read(ctx context.Context, topic string, after int64, limit int) ([]Message, error) {
	rows, err := p.Reader.Read(ctx, topic, after, limit)
	if err == nil && len(rows) == 0 {
		select {
		case p.idle <- struct{}{}:
		default:
		}
	}
	return rows, err
}

func TestSQLiteLocalDelivery(t *testing.T) {
	db := testdb.SQLite(t, SQLiteMigrations())
	var hub Hub
	key := encryption(t, make([]byte, 32))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	source := idleSQLite{Reader: Log{DB: sqlite.Wrap(db)}.Encrypted(key), idle: make(chan struct{}, 1)}
	s := &Listener{Source: source, Hub: &hub, PollInterval: time.Hour}
	sub, startErr := s.Resume("room", 0)
	if startErr != nil {
		t.Fatal(startErr)
	}
	defer sub.Close()
	done := make(chan error, 1)
	go func() {
		for i := int64(1); i <= 3; i++ {
			m, err := sub.Next(ctx)
			if err != nil {
				done <- err
				return
			}
			if m.Position != i || string(m.Payload) != "hello" {
				done <- errors.New("unexpected delivery")
				return
			}
		}
		done <- nil
	}()
	select {
	case <-source.idle:
	case err := <-done:
		t.Fatal("unexpected completion", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	writeErr := sqlitetest.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		writer := Log{DB: tx, Hub: &hub}.Encrypted(key)
		if _, err := writer.Broadcast(ctx, "room", []byte("hello")); err != nil {
			return err
		}
		batch := []Broadcast{{Topic: "room", Payload: []byte("hello")}, {Topic: "room", Payload: []byte("hello")}}
		return writer.BroadcastBatch(ctx, batch)
	})
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Each iteration waits for the empty read before writing, so the polling
// case measures a publication that just missed a snapshot.
func BenchmarkSQLiteDelivery(b *testing.B) {
	b.Run("poll", func(b *testing.B) { benchmarkSQLiteDelivery(b, nil) })
	b.Run("hub", func(b *testing.B) { benchmarkSQLiteDelivery(b, new(Hub)) })
}

func benchmarkSQLiteDelivery(b *testing.B, hub *Hub) {
	db := testdb.SQLite(b, SQLiteMigrations())
	reader := idleSQLite{Reader: Log{DB: sqlite.Wrap(db)}, idle: make(chan struct{}, 1)}
	listener := &Listener{Source: reader, Hub: hub}
	sub, err := listener.Resume("room", 0)
	if err != nil {
		b.Fatal(err)
	}
	defer sub.Close()
	ctx := b.Context()
	done := make(chan error, 1)
	for b.Loop() {
		go func() {
			_, readErr := sub.Next(ctx)
			done <- readErr
		}()
		select {
		case <-reader.idle:
		case err := <-done:
			b.Fatal("expected empty snapshot", err)
		}
		err := sqlitetest.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
			_, err := (Log{DB: tx, Hub: hub}).Broadcast(ctx, "room", []byte("hello"))
			return err
		})
		if err != nil {
			b.Fatal(err)
		}
		if err := <-done; err != nil {
			b.Fatal(err)
		}
	}
}
