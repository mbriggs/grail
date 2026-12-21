// Build this test against each pinned revision and the candidate.
// Only persisted application state and the test key cross the process boundary.
package upgrade_test

import (
	"context"
	"database/sql"

	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/job"
	queues "github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
	_ "modernc.org/sqlite"
)

func sqliteDeferred(ctx context.Context, db *sql.DB) deferredJobs {
	const queue queues.Queue[string] = "deferred"
	worker := queues.Runner[string]{Queue: queue, Attempts: 1}
	return deferredJobs{
		enqueue: func(deadline time.Time) error {
			return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
				if err := queue.EnqueueWith(ctx, tx, "scheduled", job.Options{At: deadline}); err != nil {
					return err
				}
				return queue.Enqueue(ctx, tx, "parked")
			})
		},
		stats: func() (queueStats, error) { return queue.Stats(ctx, sqliteDB(db)) },
		perform: func(handler func(context.Context, int64, string) error) (bool, error) {
			poll, err := queues.Select(sqliteDB(db), nil, worker.Handle(handler))
			if err != nil {
				return false, err
			}
			return poll(ctx)
		},
		retry: func() error {
			failures, err := queue.Failures(ctx, sqliteDB(db), 0, 2)
			if err != nil || len(failures) != 1 || failures[0].Attempts != 1 {
				return fmt.Errorf("parked job %+v: %v", failures, err)
			}
			ok, err := queue.Retry(ctx, sqliteDB(db), failures[0].FailureID)
			if err != nil || !ok {
				return fmt.Errorf("retried=%t: %v", ok, err)
			}
			return nil
		},
		advance: func(at time.Time) (int, error) {
			changed, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE queue=? AND available_at=?", string(queue), at.UnixMilli())
			if err != nil {
				return 0, err
			}
			n, err := changed.RowsAffected()
			return int(n), err
		},
	}
}

func TestUpgrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	open := func(path string, scripts fs.FS) *sql.DB {
		t.Helper()
		runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{scripts}}
		check(runner.Migrate(ctx))
		db, err := openSQLite(ctx, path)
		check(err)
		t.Cleanup(func() { check(db.Close()) })
		return db
	}
	db := open("store.db", queues.Migrations())
	cacheDB := open("cache.db", cache.SQLiteMigrations())
	log := sqliteLog{DB: sqliteDB(open("messages.db", cable.SQLiteMigrations()))}
	check(os.MkdirAll("uploads", 0700))
	root, err := os.OpenRoot("uploads")
	check(err)
	defer root.Close()
	disk := storage.Disk{Root: root}
	secret, err := os.ReadFile("key")
	check(err)
	ring, err := cache.NewKeyring(secret)
	check(err)
	values := cache.Typed(sqliteCache(cacheDB), cache.Text[string]{}).Encrypted(ring)
	cookie, err := web.NewEncryptedCookie[string]("session", secret)
	check(err)
	verifier, err := signed.New[string]("order", secret)
	check(err)
	const queue queues.Queue[string] = "orders"

	write := func(id string) {
		t.Helper()
		req := httptest.NewRequest("GET", "https://shop.example/", nil)
		rec := httptest.NewRecorder()
		check(cookie.Set(rec, req, id, time.Time{}))
		res := rec.Result()
		defer func() { check(res.Body.Close()) }()
		req.AddCookie(res.Cookies()[0])
		token, err := verifier.Sign(id, time.Time{})
		check(err)
		check(values.Set(ctx, id, id, 0))
		key, err := disk.Reserve()
		check(err)
		published, err := disk.Publish(key, "original", strings.NewReader(id), 1024, nil)
		check(err)
		if !published {
			t.Fatal("missing publication")
		}
		pos, err := log.Broadcast(ctx, "orders", []byte(id))
		check(err)
		check(sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
			if _, insertErr := tx.ExecContext(ctx, "INSERT INTO orders VALUES(?,?,?,?,?)", id, token, req.Header.Get("Cookie"), key, pos); insertErr != nil {
				return insertErr
			}
			return queue.EnqueueWith(ctx, tx, id, orderOptions(id))
		}))
	}
	read := func(id string) {
		t.Helper()
		var token, header, key string
		var pos int64
		check(db.QueryRowContext(ctx, "SELECT token,header,blob,position FROM orders WHERE id=?", id).Scan(&token, &header, &key, &pos))
		body, err := root.ReadFile(key + "/original")
		check(err)
		messages, err := log.Read(ctx, "orders", pos-1, 1)
		check(err)
		if string(body) != id || len(messages) != 1 || messages[0].Position != pos || string(messages[0].Payload) != id {
			t.Fatalf("missing blob or retained message for %s", id)
		}
		req := httptest.NewRequest("GET", "https://shop.example/", nil)
		req.Header.Set("Cookie", header)
		session, err := cookie.Get(req)
		if currentReader() && id != "candidate" {
			if !errors.Is(err, http.ErrNoCookie) || session != "" {
				t.Fatalf("expected expired session for %q: %v", id, err)
			}
		} else if err != nil || session != id {
			t.Fatalf("invalid session for %q: %v", id, err)
		}
		order, err := verifier.Verify(token)
		check(err)
		checkCache(t, ctx, values, id)
		if order != id {
			t.Fatalf("state mismatch for %q", id)
		}
	}
	chain := os.Getenv("UPGRADE_CHAIN") == "1"
	phase := os.Getenv("PHASE")
	if phase == "ancestor" || (phase == "old" && !chain) {
		_, err := db.ExecContext(ctx, "CREATE TABLE orders(id TEXT PRIMARY KEY,token TEXT,header TEXT,blob TEXT,position INTEGER)")
		check(err)
	}
	sqliteDeferred(ctx, db).handover(t, phase, chain)
	switch phase {
	case "ancestor":
		write("ancestor")
	case "old":
		if chain {
			read("ancestor")
		}
		write("prior")
		check(os.WriteFile(t.Name()+".ready", nil, 0600))
		for {
			var count int
			check(db.QueryRowContext(ctx, "SELECT count(*) FROM orders WHERE id='candidate'").Scan(&count))
			if count == 1 {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		read("candidate")
		write("overlap")
	case "new":
		read("prior")
		write("candidate")
	case "cutover":
		check(values.Set(ctx, "after-cutover", "current", 0))
		current, found, cacheErr := values.Get(ctx, "after-cutover")
		check(cacheErr)
		if !found || current != "current" {
			t.Fatal("lost current format")
		}
		want := orders(chain)
		for i, id := range want {
			read(id)
			stats, err := queue.Stats(ctx, sqliteDB(db))
			check(err)
			checkReservations(t, stats, want, i)
			handler := queues.Runner[string]{Queue: queue}.Handle(func(_ context.Context, _ int64, got string) error {
				if got != id {
					return fmt.Errorf("got %q want %q", got, id)
				}
				return nil
			})
			poll, err := queues.Select(sqliteDB(db), nil, handler)
			check(err)
			ran, err := poll(ctx)
			check(err)
			if !ran {
				t.Fatal("lost job", id)
			}
		}
		stats, err := queue.Stats(ctx, sqliteDB(db))
		check(err)
		checkReservations(t, stats, want, len(want))
	default:
		t.Fatal("missing PHASE")
	}
}
