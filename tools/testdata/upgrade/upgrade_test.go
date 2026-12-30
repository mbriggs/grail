// Package upgrade_test shares a database between the Grail that apps run now and the next one.
//
// The verifier builds this package in both checkouts. The old program keeps serving while the
// new one migrates and starts, as in a rolling deploy. The programs agree only on the phases,
// the table of orders and the names below, so keep those when you change the rest.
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
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
	_ "modernc.org/sqlite"
)

// Give each component its own version range in one shared application history.
func scripts(t *testing.T, sources ...fs.FS) fs.FS {
	t.Helper()
	files := fstest.MapFS{}
	for i, src := range sources {
		names, err := fs.Glob(src, "*.sql")
		if err != nil || len(names) == 0 {
			t.Fatal(names, err)
		}
		for _, name := range names {
			data, err := fs.ReadFile(src, name)
			if err != nil {
				t.Fatal(err)
			}
			files[fmt.Sprintf("%d%s", i+1, name)] = &fstest.MapFile{Data: data}
		}
	}
	return files
}

func TestUpgrade(t *testing.T) {
	t.Run("PostgreSQL", func(t *testing.T) {
		t.Parallel()
		history := scripts(t, job.Migrations(), cache.Migrations(), cable.Migrations())
		url := os.Getenv("UPGRADE_URL")
		check(t, migrate.Runner{Connect: migratepg.Connect, URL: url, Sources: []fs.FS{history}}.Migrate(t.Context()))
		// Migrations need a direct connection. The rest also works through a pooler, without
		// prepared statements.
		if pool := os.Getenv("UPGRADE_POOL"); pool != "" {
			url = pool
		}
		config, err := pgxpool.ParseConfig(url)
		check(t, err)
		config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheDescribe
		db, err := pgxpool.NewWithConfig(t.Context(), config)
		check(t, err)
		t.Cleanup(db.Close)
		check(t, migrate.Check(t.Context(), pg.Wrap(db), history))
		serve(t, pg.Wrap(db), "grail_jobs.pending", "now()")
	})
	t.Run("SQLite", func(t *testing.T) {
		t.Parallel()
		history := scripts(t, job.SQLiteMigrations(), cache.SQLiteMigrations(), cable.SQLiteMigrations())
		check(t, migrate.Runner{SQLitePath: "shop.db", Sources: []fs.FS{history}}.Migrate(t.Context()))
		db, err := sqlite.OpenPool(t.Context(), "shop.db")
		check(t, err)
		t.Cleanup(func() { check(t, db.Close()) })
		serve(t, sqlite.Wrap(db), "grail_jobs_pending", "0")
	})
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const (
	orders   job.Queue[string] = "orders"
	parked   job.Queue[string] = "parked"
	handover job.Queue[string] = "handover"
)

// Jobs in this queue may not run before the last phase makes them due.
var later = time.Date(2104, 2, 29, 19, 45, 0, 123000000, time.UTC)

func serve(t *testing.T, db record.DB, jobs, due string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := shop(t, db)
	switch phase := os.Getenv("PHASE"); phase {
	case "old":
		_, err := db.Exec(ctx, "CREATE TABLE orders(id text PRIMARY KEY,token text,cookie text,blob text,position bigint)")
		check(t, err)
		s.write(ctx, t, "old")
		check(t, parked.Submit(ctx, db, "failed"))
		check(t, parked.SubmitWith(ctx, db, "scheduled", job.Options{At: later}))
		s.work(ctx, t, parked, "failed", errors.New("temporarily unavailable"))
		check(t, handover.Submit(ctx, db, "from old"))
		check(t, os.WriteFile(strings.ReplaceAll(t.Name(), "/", "-")+".ready", nil, 0600))
		for !s.exists(ctx, t, "new") {
			time.Sleep(30 * time.Millisecond)
		}
		// The new program migrated and wrote. This one still serves requests and jobs.
		s.read(ctx, t, "new")
		s.work(ctx, t, handover, "from new", nil)
		s.write(ctx, t, "overlap")
	case "new":
		s.read(ctx, t, "old")
		s.stats(ctx, t, parked, job.Stats{Scheduled: 1, Failed: 1})
		s.work(ctx, t, handover, "from old", nil)
		check(t, handover.Submit(ctx, db, "from new"))
		s.write(ctx, t, "new")
	case "after":
		// "new" raised the limit to two before "overlap" lowered it to one again. The jobs
		// that had a place keep it, and none that waits may take the first one that is free.
		want := []string{"old", "new", "overlap"}
		ready := []int64{2, 1, 1}
		for i, id := range want {
			s.read(ctx, t, id)
			s.stats(ctx, t, orders, job.Stats{Ready: ready[i], Blocked: int64(len(want)-i) - ready[i]})
			s.work(ctx, t, orders, id, nil)
		}
		failures, err := parked.Failures(ctx, db, 0, 2)
		if err != nil || len(failures) != 1 || failures[0].Attempts != 1 {
			t.Fatalf("failed job: %+v %v", failures, err)
		}
		n, err := parked.Retry(ctx, db, failures[0].ID)
		if err != nil || n != 1 {
			t.Fatalf("retried %d jobs: %v", n, err)
		}
		s.work(ctx, t, parked, "failed", nil)
		s.stats(ctx, t, parked, job.Stats{Scheduled: 1})
		_, err = db.Exec(ctx, "UPDATE "+jobs+" SET available_at="+due+" WHERE queue='parked'")
		check(t, err)
		s.work(ctx, t, parked, "scheduled", nil)
	default:
		t.Fatalf("unknown phase %q", phase)
	}
}

type state struct {
	db       record.DB
	log      cable.Log
	values   cache.Values[string]
	disk     storage.Disk
	root     *os.Root
	cookie   *web.EncryptedCookie[string]
	verifier *signed.Verifier[string]
}

func shop(t *testing.T, db record.DB) state {
	t.Helper()
	key, err := os.ReadFile("key")
	check(t, err)
	ring, err := cache.NewKeyring(key)
	check(t, err)
	cookie, err := web.NewEncryptedCookie[string]("session", key)
	check(t, err)
	verifier, err := signed.New[string]("order", key)
	check(t, err)
	check(t, os.MkdirAll("uploads", 0700))
	root, err := os.OpenRoot("uploads")
	check(t, err)
	t.Cleanup(func() { check(t, root.Close()) })
	return state{db: db, log: cable.Log{DB: db}, values: cache.Typed(cache.Store{DB: db}, cache.Text[string]{}).Encrypted(ring),
		disk: storage.Disk{Root: root}, root: root, cookie: cookie, verifier: verifier}
}

// write leaves an order in every place that keeps data across a deploy.
func (s state) write(ctx context.Context, t *testing.T, id string) {
	t.Helper()
	req, rec := httptest.NewRequest("GET", "https://shop.example/", nil), httptest.NewRecorder()
	check(t, s.cookie.Set(rec, req, id, time.Time{}))
	cookie, err := http.ParseSetCookie(rec.Header().Get("Set-Cookie"))
	check(t, err)
	req.AddCookie(cookie)
	token, err := s.verifier.Sign(id, time.Time{})
	check(t, err)
	check(t, s.values.Set(ctx, id, id, 0))
	blob, err := s.disk.Reserve()
	check(t, err)
	if ok, err := s.disk.Publish(blob, "original", strings.NewReader(id), 1024, nil); !ok || err != nil {
		t.Fatal("no upload", err)
	}
	limit := int32(1)
	if id == "new" {
		limit = 2
	}
	check(t, s.db.Transaction(ctx, func(tx record.Tx) error {
		position, err := (cable.Log{DB: tx}).Broadcast(ctx, "orders", []byte(id))
		if err != nil {
			return err
		}
		if err := orders.EnqueueWith(ctx, tx, id, job.Options{Concurrency: job.Concurrency{Key: "shop", Limit: limit}}); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "INSERT INTO orders VALUES($1,$2,$3,$4,$5)", id, token, req.Header.Get("Cookie"), blob, position)
		return err
	}))
}

func (s state) read(ctx context.Context, t *testing.T, id string) {
	t.Helper()
	var token, header, blob string
	var position int64
	check(t, record.ScanRow(ctx, s.db, "SELECT token,cookie,blob,position FROM orders WHERE id=$1", []any{id}, &token, &header, &blob, &position))
	req := httptest.NewRequest("GET", "https://shop.example/", nil)
	req.Header.Set("Cookie", header)
	session, err := s.cookie.Get(req)
	if err != nil || session != id {
		t.Errorf("session of %q: %q %v", id, session, err)
	}
	if order, err := s.verifier.Verify(token); err != nil || order != id {
		t.Errorf("signed token of %q: %q %v", id, order, err)
	}
	if value, found, err := s.values.Get(ctx, id); err != nil || !found || value != id {
		t.Errorf("cached value of %q: %q %t %v", id, value, found, err)
	}
	if body, err := s.root.ReadFile(blob + "/original"); err != nil || string(body) != id {
		t.Errorf("upload of %q: %q %v", id, body, err)
	}
	messages, err := s.log.Read(ctx, "orders", position-1, 1)
	if err != nil || len(messages) != 1 || messages[0].Position != position || string(messages[0].Payload) != id {
		t.Errorf("message of %q: %+v %v", id, messages, err)
	}
}

func (s state) exists(ctx context.Context, t *testing.T, id string) bool {
	t.Helper()
	err := record.ScanRow(ctx, s.db, "SELECT id FROM orders WHERE id=$1", []any{id}, &id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return err == nil
}

// work runs one job, which must be want. A failure parks it at once.
func (s state) work(ctx context.Context, t *testing.T, queue job.Queue[string], want string, failure error) {
	t.Helper()
	var got string
	runner := job.Runner[string]{Queue: queue, Attempts: 1}
	poll, err := job.Select(s.db, nil, runner.Handle(func(_ context.Context, _ int64, value string) error { got = value; return failure }))
	check(t, err)
	if ran, err := poll(ctx); !ran || got != want || !errors.Is(err, failure) {
		t.Fatalf("worked %t on %q, want %q: %v", ran, got, want, err)
	}
}

func (s state) stats(ctx context.Context, t *testing.T, queue job.Queue[string], want job.Stats) {
	t.Helper()
	got, err := queue.Stats(ctx, s.db)
	got.Latency = 0
	if err != nil || got != want {
		t.Fatalf("%s: got %+v, want %+v: %v", queue, got, want, err)
	}
}
