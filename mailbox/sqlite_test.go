package mailbox

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func sqliteMailbox(t *testing.T) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	if _, err := migrate.Copy(dir, "mailbox", SQLiteMigrations()); err != nil {
		t.Fatal(err)
	}
	db := testdb.SQLite(t, sqlitejob.Migrations(), os.DirFS(dir))
	db.SetMaxOpenConns(4)
	return db
}

func TestSQLiteRelayRetry(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), sqliteMailbox(t)
	const raw = "To: help@example.org\r\n\r\nhello"
	relay := Relay{DB: sqlite.Wrap(db), Password: "secret", MaxBytes: int64(len(raw))}
	post := func(status, count int) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "POST", "https://example.org/", strings.NewReader(raw))
		req.SetBasicAuth("actionmailbox", relay.Password)
		req.Header.Set("Content-Type", "message/rfc822")
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, req)
		var receipts, jobs int
		err := db.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM grail_mailbox_inbound_emails),
 (SELECT count(*) FROM grail_jobs_pending WHERE queue=?)`, route).Scan(&receipts, &jobs)
		if err != nil || w.Code != status || receipts != count || jobs != count {
			t.Fatalf("status %d, receipts %d, jobs %d, err %v", w.Code, receipts, jobs, err)
		}
	}
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER refuse BEFORE INSERT ON grail_jobs_pending
 BEGIN SELECT RAISE(ABORT, 'queue unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	post(500, 0)
	if _, err := db.ExecContext(ctx, "DROP TRIGGER refuse"); err != nil {
		t.Fatal(err)
	}
	post(204, 1)
	post(204, 1)
}

// A relay must not acknowledge a savepoint that its caller could roll back.
func TestRelayRequiresOuterCommit(t *testing.T) {
	ctx := t.Context()
	db := sqlite.Wrap(sqliteMailbox(t))
	err := db.Transaction(ctx, func(tx record.Tx) error {
		relay := Relay{DB: tx, Password: "secret", MaxBytes: 256}
		req := httptest.NewRequestWithContext(ctx, "POST", "https://example.org/", strings.NewReader("To: help@example.org\r\n\r\nhello"))
		req.SetBasicAuth("actionmailbox", relay.Password)
		req.Header.Set("Content-Type", "message/rfc822")
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, req)
		if w.Code != 404 {
			t.Fatalf("nested relay returned %d", w.Code)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteReceiptLifecycle(t *testing.T) {
	for _, tc := range receiptCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := sqliteMailbox(t)
			var reports int
			ctx := report.WithSubscriber(t.Context(), "capture", func(ctx context.Context, e report.Event) {
				if e.Source == string(route) {
					var status string
					if err := db.QueryRowContext(ctx, "SELECT status FROM grail_mailbox_inbound_emails WHERE id=?", e.Fields["receipt_id"]).Scan(&status); err != nil || status != "failed" {
						t.Error(status, err)
					}
					reports++
				}
			})
			if _, err := db.ExecContext(ctx, "CREATE TABLE effects(id int)"); err != nil {
				t.Fatal(err)
			}
			raw, valid := tc.source()
			if fresh, err := Receive(ctx, sqlite.Wrap(db), raw); !fresh || err != nil {
				t.Fatal(fresh, err)
			}
			r := Router{Attempts: tc.attempts, Wait: job.Fixed(0, 0)}
			if ok, err := r.ProcessOne(ctx, sqlite.Wrap(db), nil); ok || err == nil {
				t.Fatal(ok, err)
			}
			var cause error
			var called bool

			poll, bindErr := r.Poll(sqlite.Wrap(db), func(ctx context.Context, tx record.Tx, msg *mail.Message) error {
				called = true
				body, err := io.ReadAll(msg.Body)
				if err != nil || string(body) != "hello" {
					t.Fatal(string(body), err)
				}
				const query = "SELECT status FROM grail_mailbox_inbound_emails"
				var local, committed string
				if err := record.ScanRow(ctx, tx, query, nil, &local); err != nil || local != "processing" {
					t.Fatal(local, err)
				}
				if err := db.QueryRowContext(ctx, query).Scan(&committed); err != nil || committed != "pending" {
					t.Fatal(committed, err)
				}
				if _, err := tx.Exec(ctx, "INSERT INTO effects VALUES(1)"); err != nil {
					t.Fatal(err)
				}
				return cause
			})
			if bindErr != nil {
				t.Fatal(bindErr)
			}
			for i, result := range tc.results {
				cause, called = result, false
				if fresh, err := Receive(ctx, sqlite.Wrap(db), raw); fresh || err != nil {
					t.Fatal(fresh, err)
				}
				if n, err := PurgeBatch(ctx, sqlite.Wrap(db), time.Now().Add(time.Hour), 1); n != 0 || err != nil {
					t.Fatal(n, err)
				}
				ok, err := poll(ctx)
				want := cause
				if i == len(tc.results)-1 {
					want = nil
				}
				if !ok || !errors.Is(err, want) || called != valid {
					t.Fatal(ok, err, called)
				}
			}
			var status string
			var processed int64
			var effects, jobs int
			err := db.QueryRowContext(ctx, `SELECT status,processed_at,(SELECT count(*) FROM effects),(SELECT count(*) FROM grail_jobs_pending) FROM grail_mailbox_inbound_emails`).Scan(&status, &processed, &effects, &jobs)
			if err != nil || status != tc.status || jobs != 0 || effects > 1 || (effects == 1) != (status == "delivered") || reports > 1 || (reports == 1) != (status == "failed") {
				t.Fatal(status, effects, jobs, reports, err)
			}
			if fresh, err := Receive(ctx, sqlite.Wrap(db), raw); fresh || err != nil {
				t.Fatal(fresh, err)
			}
			cutoff := time.UnixMilli(processed)
			if n, err := PurgeBatch(ctx, sqlite.Wrap(db), cutoff, 1); n != 0 || err != nil {
				t.Fatal(n, err)
			}
			if n, err := PurgeBatch(ctx, sqlite.Wrap(db), cutoff.Add(time.Nanosecond), 1); n != 1 || err != nil {
				t.Fatal(n, err)
			}
		})
	}
}

func TestSQLiteReceiptMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "mail.sqlite")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{SQLiteMigrations()}}
	if err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	if ok, err := Receive(ctx, sqlite.Wrap(db), []byte("no queue")); ok || err == nil {
		t.Fatal(ok, err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM grail_mailbox_inbound_emails").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO grail_mailbox_inbound_emails(digest,source) VALUES(zeroblob(32),x'01')"); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 0); err == nil {
		t.Fatal("lost receipt")
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM grail_mailbox_inbound_emails"); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 0); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteBounceRecovery(t *testing.T) {
	ctx, db := t.Context(), sqliteMailbox(t)
	const notices sqlitejob.Queue[int] = "tickets.closed"
	run := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	run("CREATE TABLE rejected(id integer)")
	run(`CREATE TRIGGER refuse BEFORE INSERT ON grail_jobs_pending WHEN NEW.queue='tickets.closed'
 BEGIN SELECT RAISE(ABORT,'notification fault'); END`)
	handle := func(ctx context.Context, tx record.Tx, m *mail.Message) error {
		clear(m.Header)
		if _, err := tx.Exec(ctx, "INSERT INTO rejected VALUES(74)"); err != nil {
			return err
		}
		return BounceWith(notices, 74)
	}
	receive := func(raw string) {
		t.Helper()
		if ok, err := Receive(ctx, sqlite.Wrap(db), []byte(raw)); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	receive("To: desk@example.org\r\n\r\nHello")
	r := Router{}
	if ok, err := r.ProcessOne(ctx, sqlite.Wrap(db), handle); !ok || err == nil {
		t.Fatal(ok, err)
	}
	parked, err := sqliteRoute.Failures(ctx, sqlite.Wrap(db), 0, 2)
	if err != nil || len(parked) != 1 {
		t.Fatal(parked, err)
	}
	var id int64
	if scanErr := db.QueryRowContext(ctx, "SELECT id FROM grail_mailbox_inbound_emails WHERE status='pending'").Scan(&id); scanErr != nil {
		t.Fatal(scanErr)
	}
	if ok, retrySQLiteErr := Retry(ctx, sqlite.Wrap(db), id); ok || retrySQLiteErr != nil {
		t.Fatal(ok, retrySQLiteErr)
	}
	run("DROP TRIGGER refuse")
	if ok, retryErr := sqliteRoute.Retry(ctx, sqlite.Wrap(db), parked[0].FailureID); !ok || retryErr != nil {
		t.Fatal(ok, retryErr)
	}
	receive("Auto-Submitted: auto-replied\r\n\r\nAutomatic")
	for range 2 {
		if ok, processOneSQLiteErr := r.ProcessOne(ctx, sqlite.Wrap(db), handle); !ok || processOneSQLiteErr != nil {
			t.Fatal(ok, processOneSQLiteErr)
		}
	}
	var bounces, effects, queued int
	err = db.QueryRowContext(ctx, `SELECT count(*),(SELECT count(*) FROM rejected),(SELECT count(*) FROM grail_jobs_pending)
 FROM grail_mailbox_inbound_emails WHERE status='bounced'`).Scan(&bounces, &effects, &queued)
	if err != nil || bounces != 2 || effects != 0 || queued != 1 {
		t.Fatal(bounces, effects, queued, err)
	}
	var ticket int
	registered, registerErr := notices.Handle(func(_ context.Context, _ int64, n int) error { ticket = n; return nil }).Poll(sqlite.Wrap(db))
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	ok, err := registered(ctx)
	if !ok || err != nil || ticket != 74 {
		t.Fatal(ok, ticket, err)
	}
}

func TestSQLiteRetryRace(t *testing.T) {
	ctx, db := t.Context(), sqliteMailbox(t)
	raw := []byte("Message-ID: <same@example.org>\r\n\r\nbody")
	once := func(claim func() (bool, error)) {
		t.Helper()
		const clients = 8
		start := make(chan struct{})
		type result struct {
			err error
			won bool
		}
		results := make(chan result, clients)
		for range clients {
			go func() {
				<-start
				won, err := claim()
				results <- result{won: won, err: err}
			}()
		}
		close(start)
		winners := 0
		for range clients {
			got := <-results
			if got.err != nil {
				t.Error(got.err)
			}
			if got.won {
				winners++
			}
		}
		var jobs int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM grail_jobs_pending").Scan(&jobs); err != nil || jobs != 1 || winners != 1 {
			t.Fatal(jobs, winners, err)
		}
	}
	once(func() (bool, error) { return Receive(ctx, sqlite.Wrap(db), raw) })
	r := Router{Attempts: 1}
	if ok, err := r.ProcessOne(ctx, sqlite.Wrap(db), func(context.Context, record.Tx, *mail.Message) error { return errors.New("exhaust") }); !ok || err != nil {
		t.Fatal(ok, err)
	}
	var id int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM grail_mailbox_inbound_emails WHERE status='failed'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	once(func() (bool, error) { return Retry(ctx, sqlite.Wrap(db), id) })
	if ok, err := r.ProcessOne(ctx, sqlite.Wrap(db), func(context.Context, record.Tx, *mail.Message) error { return nil }); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if n, err := PurgeBatch(ctx, sqlite.Wrap(db), time.Now().Add(time.Hour), 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	once(func() (bool, error) { return Receive(ctx, sqlite.Wrap(db), raw) })
	if ok, err := Retry(ctx, sqlite.Wrap(db), id); ok || err != nil {
		t.Fatal(ok, err)
	}
	var next int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM grail_mailbox_inbound_emails").Scan(&next); err != nil || next <= id {
		t.Fatal(next, err)
	}
}

func TestSQLiteRedeliveryDuringPurge(t *testing.T) {
	ctx, db := t.Context(), sqliteMailbox(t)
	db.SetMaxOpenConns(2)
	raw := []byte("Message-ID: <first@example.org>\r\n\r\nbody")
	for _, source := range [][]byte{raw, []byte("To: b@example.org\r\n\r\nother")} {
		if ok, err := Receive(ctx, sqlite.Wrap(db), source); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if ok, err := (Router{}).ProcessOne(ctx, sqlite.Wrap(db), func(context.Context, record.Tx, *mail.Message) error { return nil }); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	// Ties must retain a deterministic page boundary.
	if _, err := db.ExecContext(ctx, "UPDATE grail_mailbox_inbound_emails SET processed_at=100"); err != nil {
		t.Fatal(err)
	}
	for _, commit := range []bool{false, true} {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if n, purgeBatchSQLiteErr := PurgeBatch(ctx, sqlite.Wrap(tx), time.UnixMilli(101), 1); purgeBatchSQLiteErr != nil || n != 1 {
			t.Fatal(n, purgeBatchSQLiteErr)
		}
		// The second physical connection must return contention, never a
		// speculative duplicate acknowledgment while the deletion is in flight.
		if _, execErr := db.ExecContext(ctx, "PRAGMA busy_timeout=0"); execErr != nil {
			t.Fatal(execErr)
		}
		ok, err := Receive(ctx, sqlite.Wrap(db), raw)
		var busy interface{ Code() int }
		if ok || !errors.As(err, &busy) || busy.Code() != 5 {
			t.Fatal(ok, err)
		}
		if commit {
			err = tx.Commit()
		} else {
			err = tx.Rollback()
		}
		if err != nil {
			t.Fatal(err)
		}
		if fresh, err := Receive(ctx, sqlite.Wrap(db), raw); err != nil || fresh != commit {
			t.Fatal(fresh, err)
		}
	}
}
