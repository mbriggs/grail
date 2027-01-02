package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	_ "modernc.org/sqlite"
)

func TestWALPool(t *testing.T) {
	t.Run("automatic", func(t *testing.T) { checkPool(t, "1000") })
	t.Run("background", func(t *testing.T) { checkPool(t, "0", BackgroundCheckpoints) })
}

func checkPool(t *testing.T, auto string, options ...Option) {
	path := filepath.Join(t.TempDir(), "shop ?#&%.sqlite3")
	if db, err := OpenPool(t.Context(), path, options...); err == nil {
		testcases.Close(t, db)
		t.Fatal("opened a missing database")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("missing file was created: %v", err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	db, err := OpenPool(ctx, path, options...)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	if db.Stats().MaxOpenConnections != 1 {
		t.Fatal(db.Stats())
	}
	db.SetMaxOpenConns(3)
	for range 3 {
		c, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, c)
		for key, want := range map[string]string{"journal_mode": "wal", "foreign_keys": "1", "busy_timeout": "5000", "wal_autocheckpoint": auto, "synchronous": "2", "journal_size_limit": "67108864"} {
			var got string
			if err := c.QueryRowContext(t.Context(), "PRAGMA "+key).Scan(&got); err != nil || got != want {
				t.Fatalf("%s=%q want %q: %v", key, got, want, err)
			}
		}
	}
}

// Observe the WAL without moving the checkpoint. Pin a snapshot while both
// independent application pools write, then leave only the second pool alive.
func TestPassiveCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shop.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		start := func() *sql.DB {
			db, err := OpenPool(t.Context(), path, BackgroundCheckpoints)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			return db
		}
		exec := func(db *sql.DB, statement string) {
			if _, err := db.ExecContext(t.Context(), statement); err != nil {
				t.Fatal(err)
			}
		}
		server := start()
		exec(server, "CREATE TABLE items(id INTEGER PRIMARY KEY)")
		worker := start()
		reader, err := sqlitefile.OpenExisting(path, false)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, reader)
		reader.SetMaxOpenConns(1)
		progress := func(done bool) {
			t.Helper()
			var busy, frames, copied int
			scanErr := reader.QueryRowContext(t.Context(), "PRAGMA wal_checkpoint(NOOP)").Scan(&busy, &frames, &copied)
			if scanErr != nil || busy != 0 || frames <= 0 || copied < 0 || (frames == copied) != done {
				t.Fatalf("expected complete=%t, frames=%d copied=%d busy=%d: %v", done, frames, copied, busy, scanErr)
			}
		}
		synctest.Wait()
		time.Sleep(time.Second)
		synctest.Wait()
		progress(true)
		exec(reader, "BEGIN; SELECT * FROM items")
		exec(server, "INSERT INTO items VALUES(1)")
		exec(worker, "INSERT INTO items VALUES(2)")
		time.Sleep(time.Second)
		synctest.Wait()
		if closeErr := server.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		exec(reader, "ROLLBACK")
		progress(false)
		// The checkpoint must run even with the only app connection leased.
		conn, err := worker.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		// On fake time both pools checkpoint at the same instant. The worker may have found
		// the server's in progress three times, and then it waits two seconds.
		time.Sleep(3 * time.Second)
		synctest.Wait()
		progress(true)
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		exec(worker, "INSERT INTO items VALUES(3)")
		progress(false)
		if err := worker.Close(); err != nil {
			t.Fatal(err)
		}
		progress(true)
	})
}

func TestCheckpointShutdown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		db, err := OpenPool(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		ctx, cancel := context.WithCancel(t.Context())
		c := &walConnector{maintenance: db, cancel: cancel, done: make(chan struct{})}
		entered, release := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(c.done)
			checkpointLoop(ctx.Done(), func() error {
				close(entered)
				<-release
				return c.checkpoint(ctx)
			})
		}()
		<-entered
		closed := make(chan error, 1)
		go func() { closed <- c.Close() }()
		<-ctx.Done()
		synctest.Wait()
		// The worker must retain its connection until the active tick finishes.
		early := len(closed) != 0
		err = db.PingContext(t.Context())
		close(release)
		if closeErr := <-closed; early || err != nil || closeErr != nil {
			t.Fatalf("early close=%t, ping=%v, close=%v", early, err, closeErr)
		}
		if db.PingContext(t.Context()) == nil {
			t.Fatal("maintenance pool survived shutdown")
		}
	})
}

func TestCheckpointBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stop := make(chan struct{})
		calls := make(chan time.Time, 5)
		done := make(chan struct{})
		go func() {
			defer close(done)
			attempt := 0
			checkpointLoop(stop, func() error {
				attempt++
				calls <- time.Now()
				if attempt == 3 {
					return nil
				}
				return errors.New("injected failure")
			})
		}()
		last := time.Now()
		for _, delay := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, 250 * time.Millisecond} {
			select {
			case now := <-calls:
				if now.Sub(last) != delay {
					t.Fatalf("waited %s, want %s", now.Sub(last), delay)
				}
				last = now
			case <-time.After(2 * time.Second):
				t.Fatal("missing checkpoint")
			}
		}
		close(stop)
		<-done
		if time.Since(last) != 0 || len(calls) != 0 {
			t.Fatal("stop waited for retry")
		}
	})
}

// The helper exits without Close. The other process must continue copying
// frames even when there is no opportunity for an exit checkpoint.
func TestCheckpointProcess(t *testing.T) {
	const key = "GRAIL_WAL_TEST_CHILD"
	if path := os.Getenv(key); path != "" {
		db, err := OpenPool(t.Context(), path, BackgroundCheckpoints)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "INSERT INTO items VALUES(1)"); err != nil {
			t.Fatal(err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "shared.sqlite3")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := OpenPool(t.Context(), path, BackgroundCheckpoints)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := testcases.Reexec(ctx, "-test.run=^TestCheckpointProcess$")
	cmd.Env = append(os.Environ(), key+"="+path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM items").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO items VALUES(2)"); err != nil {
		t.Fatal(err)
	}
	for {
		var busy, frames, copied int
		if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(NOOP)").Scan(&busy, &frames, &copied); err != nil {
			t.Fatal(err)
		}
		if busy == 0 && frames > 0 && frames == copied {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("checkpoint stalled: %d/%d", copied, frames)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestWriterWaitHonorsTransactionDeadline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := OpenPool(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	db.SetMaxOpenConns(2)
	if _, err = db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	// Pre-open a second connection so cancellation must interrupt BEGIN
	// IMMEDIATE, not connection setup or pool admission.
	reserved, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reserved.Close() }()
	held, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if rollbackErr := held.Rollback(); rollbackErr != nil {
			t.Error(rollbackErr)
		}
	}()
	if err = reserved.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = transaction(ctx, db, func(*Tx) (int, error) { t.Fatal("entered locked writer"); return 0, nil })
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatal(err, time.Since(start))
	}
}

// Hold the only connection so a checkpoint blocks inside QueryRowContext.
// Close must interrupt the worker before its separate final checkpoint.
func TestCheckpointCancelBlockedQuery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		db, err := OpenPool(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		lease, err := db.Conn(t.Context())
		if err != nil {
			testcases.Close(t, db)
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		c := &walConnector{maintenance: db, cancel: cancel, done: make(chan struct{})}
		go c.run(ctx)
		synctest.Wait()
		time.Sleep(250 * time.Millisecond)
		synctest.Wait()
		if db.Stats().WaitCount != 1 {
			t.Errorf("expected one blocked checkpoint, got %+v", db.Stats())
		}
		closed := make(chan error, 1)
		go func() { closed <- c.Close() }()
		synctest.Wait()
		select {
		case <-c.done:
		default:
			t.Error("worker still waiting for maintenance connection after cancellation")
		}
		testcases.Close(t, lease)
		if err := <-closed; err != nil {
			t.Fatalf("final checkpoint: %v", err)
		}
	})
}

// Another process may be checkpointing while this pool closes. That process moves the log, so
// a command that has saved its work must not report a failure.
func TestCloseDuringAnotherCheckpoint(t *testing.T) {
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "busy.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	open := func(options ...Option) *sql.DB {
		t.Helper()
		db, err := OpenPool(ctx, path, options...)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	reader, other, probe := open(), open(), open()
	defer func() {
		if err := errors.Join(reader.Close(), other.Close(), probe.Close()); err != nil {
			t.Error(err)
		}
	}()
	if _, err := probe.ExecContext(ctx, "CREATE TABLE t(n); INSERT INTO t VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	// A full checkpoint holds its lock while it waits for a reader of an older snapshot.
	old, err := reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err = old.QueryRowContext(ctx, "SELECT n FROM t").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err = probe.ExecContext(ctx, "INSERT INTO t VALUES(2)"); err != nil {
		t.Fatal(err)
	}
	closing := open(BackgroundCheckpoints)
	var busy, frames, copied int
	done := make(chan error, 1)
	go func() {
		// The probe below can hold the lock for a moment. Then try again.
		for blocked := 1; blocked != 0; {
			var all, moved int
			if queryErr := other.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&blocked, &all, &moved); queryErr != nil {
				done <- queryErr
				return
			}
		}
		done <- nil
	}()
	for range 400 {
		if err = probe.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &copied); err != nil {
			t.Fatal(err)
		}
		if busy != 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if busy == 0 {
		t.Error("the other checkpoint never started")
	}
	if err = closing.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	if err = errors.Join(old.Rollback(), <-done); err != nil {
		t.Error(err)
	}
}

// Another process at work is no news until it lasts. Synctest can't hold the default
// logger for two tests at once, so this one doesn't run in parallel.
func TestCheckpointWarnings(t *testing.T) {
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(before)
	warnings := func(wait time.Duration, err error) int {
		log.Reset()
		synctest.Test(t, func(t *testing.T) {
			stop, done := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				checkpointLoop(stop, func() error { return err })
			}()
			time.Sleep(wait)
			close(stop)
			<-done
		})
		return strings.Count(log.String(), "level=WARN")
	}
	busy := fmt.Errorf("%w: another one is running", errCheckpointBusy)
	if short, long, other := warnings(10*time.Second, busy), warnings(65*time.Second, busy), warnings(time.Second, errors.New("disk")); short != 0 || long != 2 || other != 2 {
		t.Error(short, long, other)
	}
}
