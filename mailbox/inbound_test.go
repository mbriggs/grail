package mailbox

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dir := t.TempDir()
	if _, err := migrate.Copy(dir, "mailbox", Migrations()); err != nil {
		t.Fatal(err)
	}
	return testdb.Postgres(t, job.Migrations(), deliveries.Migrations(), os.DirFS(dir))
}

func TestRelay(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	const source = "To: abc@example.org\r\n\r\nbody"
	relay := Relay{DB: db, Password: "secret", MaxBytes: int64(len(source))}
	send := func(handler http.Handler, password, kind, body string, want int, change func(*http.Request)) {
		t.Helper()
		reader := strings.NewReader(body)
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://example.org/", reader)
		r.ContentLength = -1
		r.SetBasicAuth("actionmailbox", password)
		r.Header.Set("Content-Type", kind)
		if change != nil {
			change(r)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || (want == 401 && w.Header().Get("WWW-Authenticate") == "") {
			t.Fatalf("got %d, want %d", w.Code, want)
		}
		if want >= 400 && want != 500 && want != 413 && reader.Len() != len(body) {
			t.Fatal("read rejected body")
		}
	}
	const kind = "message/rfc822"
	send(Relay{}, "", kind, source, 404, nil)
	send(Relay{Password: "secret", MaxBytes: 256}, "secret", kind, source, 404, nil)
	send(relay, "secret", kind, source, 404, func(r *http.Request) { r.TLS = nil })
	send(relay, "secret", kind, source, 405, func(r *http.Request) { r.Method = "GET" })
	send(relay, "wrong", kind, source, 401, nil)
	send(relay, "secret", kind, source, 401, func(r *http.Request) { r.SetBasicAuth("other", "secret") })
	send(relay, "secret", "text/plain", source, 415, nil)
	send(relay, "secret", kind, source, 415, func(r *http.Request) { r.Header.Add("Content-Type", "text/plain") })
	send(relay, "secret", kind, source, 401, func(r *http.Request) { r.Header.Add("Authorization", "Basic invalid") })
	send(relay, "secret", kind, "", 400, nil)
	send(relay, "secret", kind, source+"!", 413, nil)
	// Fail inside enqueue after inserting the receipt.
	if _, err := db.Exec(ctx, `ALTER TABLE grail_jobs.pending ADD CONSTRAINT reject_mail CHECK (queue <> 'grail.mailbox.route')`); err != nil {
		t.Fatal(err)
	}
	send(relay, "secret", kind, source, 500, nil)
	if _, err := db.Exec(ctx, `ALTER TABLE grail_jobs.pending DROP CONSTRAINT reject_mail`); err != nil {
		t.Fatal(err)
	}
	proxy, err := web.TrustProxies(relay, "192.0.2.1/32")
	if err != nil {
		t.Fatal(err)
	}
	forward := func(r *http.Request) {
		r.TLS = nil
		r.RemoteAddr = "192.0.2.1:443"
		r.Header.Set("X-Forwarded-For", "192.0.2.9")
		r.Header.Set("X-Forwarded-Proto", "https")
	}
	send(relay, "secret", kind, source, 404, forward)
	send(proxy, "secret", kind, source, 404, func(r *http.Request) {
		forward(r)
		r.Header.Set("X-Forwarded-Proto", "http")
	})
	send(proxy, "secret", kind, source, 204, forward)
	send(relay, "secret", kind, source, 204, nil)
	var raw []byte
	if err := db.QueryRow(ctx, `SELECT source FROM grail_mailbox.inbound_emails WHERE status='pending'`).Scan(&raw); err != nil || string(raw) != source {
		t.Fatal(raw, err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM grail_jobs.pending`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestRelayHeaderMultiplicity(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	server := httptest.NewTLSServer(Relay{DB: db, Password: "secret", MaxBytes: 256})
	defer server.Close()
	for _, tc := range []struct {
		header, extra string
		status        int
	}{
		{"Authorization", "Basic invalid", 401},
		{"Content-Type", "text/plain", 415},
		{"Content-Type", "message/rfc822", 415},
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader("To: a@example.org\r\n\r\n"+tc.header))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("actionmailbox", "secret")
		req.Header.Set("Content-Type", "message/rfc822")
		req.Header.Add(tc.header, tc.extra)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if resp.StatusCode != tc.status {
			t.Errorf("%s: got %d, want %d", tc.header, resp.StatusCode, tc.status)
		}
	}
	var receipts, jobs int
	err := db.QueryRow(ctx, "SELECT (SELECT count(*) FROM grail_mailbox.inbound_emails),count(*) FROM grail_jobs.pending").Scan(&receipts, &jobs)
	if err != nil || receipts != 0 || jobs != 0 {
		t.Fatal(receipts, jobs, err)
	}
}

// The sender retries the same source after an ambiguous HTTP failure.
// Only the database knows whether the first COMMIT succeeded.
func TestRelayCommitReply(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"accepted", "rejected"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, db := t.Context(), database(t)
			if outcome == "rejected" {
				if _, err := db.Exec(ctx, `CREATE TABLE allowed(id bigint PRIMARY KEY);
 ALTER TABLE grail_mailbox.inbound_emails ADD CONSTRAINT reject_receipt FOREIGN KEY(id)
 REFERENCES allowed DEFERRABLE INITIALLY DEFERRED`); err != nil {
					t.Fatal(err)
				}
			}
			cfg := db.Config()
			cfg.MaxConns = 1
			fault := &testdb.CommandFault{Prefix: "commit", Drop: testdb.DropNextReply(cfg.ConnConfig)}
			cfg.ConnConfig.Tracer = fault
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			const source = "To: ada@example.org\r\n\r\nhello"
			relay := Relay{DB: pool, Password: "secret", MaxBytes: 256}
			post := func(status, want int) {
				t.Helper()
				r := httptest.NewRequestWithContext(ctx, "POST", "https://example.org/", strings.NewReader(source))
				r.SetBasicAuth("actionmailbox", "secret")
				r.Header.Set("Content-Type", "message/rfc822")
				w := httptest.NewRecorder()
				relay.ServeHTTP(w, r)
				if w.Code != status {
					t.Fatalf("got HTTP %d, want %d", w.Code, status)
				}
				var receipts, jobs, matched int
				err := db.QueryRow(ctx, `SELECT count(r.id),count(j.id),count(*) FILTER(WHERE r.source=$1 AND j.queue=$2)
 FROM grail_mailbox.inbound_emails r FULL JOIN grail_jobs.pending j ON j.payload=to_jsonb(r.id)`, []byte(source), string(route)).Scan(&receipts, &jobs, &matched)
				if err != nil || receipts != want || jobs != want || matched != want {
					t.Fatalf("receipts=%d jobs=%d matched=%d want=%d err=%v", receipts, jobs, matched, want, err)
				}
			}
			if outcome == "rejected" {
				post(500, 0)
				if _, err := db.Exec(ctx, "ALTER TABLE grail_mailbox.inbound_emails DROP CONSTRAINT reject_receipt"); err != nil {
					t.Fatal(err)
				}
			} else {
				post(500, 1)
			}
			fault.Check(t)
			post(204, 1)
		})
	}
}

type receiptCase struct {
	name     string
	status   string
	results  []error
	attempts int
}

func receiptCases() []receiptCase {
	transient := errors.New("retry")
	return []receiptCase{
		{name: "success", attempts: 2, results: []error{nil}, status: "delivered"},
		{name: "retry", attempts: 2, results: []error{transient, nil}, status: "delivered"},
		{name: "reject", attempts: 2, results: []error{ErrBounce}, status: "bounced"},
		{name: "wrapped rejection", attempts: 2, results: []error{errors.Join(ErrBounce, nil)}, status: "bounced"},
		{name: "mixed failure", attempts: 2, results: []error{errors.Join(ErrBounce, transient), nil}, status: "delivered"},
		{name: "no retry", attempts: 1, results: []error{transient}, status: "failed"},
		{name: "third attempt", attempts: 3, results: []error{transient, transient, nil}, status: "delivered"},
		{name: "exhaust", attempts: 2, results: []error{transient, transient}, status: "failed"},
		{name: "malformed", attempts: 2, results: []error{ErrBounce}, status: "bounced"},
		{name: "missing boundary", attempts: 2, results: []error{ErrBounce}, status: "bounced"},
		{name: "duplicate type", attempts: 2, results: []error{ErrBounce}, status: "bounced"},
		{name: "invalid type", attempts: 2, results: []error{ErrBounce}, status: "bounced"},
	}
}

func (tc receiptCase) source() ([]byte, bool) {
	raw := []byte("To: ada@example.org\r\n\r\nhello")
	bad := map[string]string{
		"malformed":        "broken header",
		"missing boundary": "Content-Type: multipart/mixed",
		"duplicate type":   "Content-Type: text/plain\r\nContent-Type: text/html",
		"invalid type":     "Content-Type: text/plain; charset",
	}[tc.name]
	if bad != "" {
		raw = []byte(bad + "\r\n\r\nhello")
	}
	return raw, bad == ""
}

func TestReceiptLifecycle(t *testing.T) {
	t.Parallel()
	for _, tc := range receiptCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), database(t)
			if _, err := db.Exec(ctx, "CREATE TABLE effects(id int)"); err != nil {
				t.Fatal(err)
			}
			raw, valid := tc.source()
			receive := func(want bool) {
				t.Helper()
				if fresh, err := Receive(ctx, db, raw); err != nil || fresh != want {
					t.Fatal(fresh, err)
				}
			}
			purge := func(before time.Time, want int64) {
				t.Helper()
				if n, err := Purge(ctx, db, before); err != nil || n != want {
					t.Fatal(n, err)
				}
			}
			future := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
			receive(true)
			router := Router{Attempts: tc.attempts, Wait: job.Fixed(0, 0)}
			if worked, err := router.ProcessOne(ctx, db, nil); worked || err == nil {
				t.Fatal("missing handler", worked, err)
			}
			for i, cause := range tc.results {
				receive(false)
				purge(future, 0)
				called := false
				worked, err := router.ProcessOne(ctx, db, func(ctx context.Context, tx pgx.Tx, msg *mail.Message) error {
					called = true
					body, err := io.ReadAll(msg.Body)
					if err != nil || string(body) != "hello" {
						t.Fatal(string(body), err)
					}
					var status string
					if err := tx.QueryRow(ctx, "SELECT status FROM grail_mailbox.inbound_emails").Scan(&status); err != nil || status != "processing" {
						t.Fatal(status, err)
					}
					// A different session sees only the committed pending receipt.
					purge(future, 0)
					if _, err := tx.Exec(ctx, "INSERT INTO effects VALUES(1)"); err != nil {
						t.Fatal(err)
					}
					return cause
				})
				// A successful terminal callback consumes the job and its error.
				want := cause
				if i == len(tc.results)-1 {
					want = nil
				}
				if !worked || !errors.Is(err, want) || called != valid {
					t.Fatal(worked, err, called)
				}
			}
			if worked, err := router.ProcessOne(ctx, db, func(context.Context, pgx.Tx, *mail.Message) error {
				t.Fatal("unexpected redelivery")
				return nil
			}); worked || err != nil {
				t.Fatal(worked, err)
			}
			var status string
			var processed time.Time
			var effects int
			if err := db.QueryRow(ctx, "SELECT status,processed_at,(SELECT count(*) FROM effects) FROM grail_mailbox.inbound_emails").Scan(&status, &processed, &effects); err != nil || status != tc.status {
				t.Fatal(status, err)
			}
			if effects > 1 || (effects == 1) != (status == "delivered") {
				t.Fatal(effects)
			}
			receive(false)
			purge(processed, 0)
			purge(processed.Add(time.Microsecond), 1)
		})
	}
}

// The digest is both the retention boundary and the duplicate barrier.
// Wait until PostgreSQL confirms the new insert is behind the delete.
func TestRedeliveryDuringPurge(t *testing.T) {
	router := Router{}
	for _, outcome := range []string{"commit", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			db := database(t)
			raw := []byte("Message-ID: <same@example.org>\r\n\r\nhello")
			if fresh, err := Receive(ctx, db, raw); err != nil || !fresh {
				t.Fatal(fresh, err)
			}
			handle := func(context.Context, pgx.Tx, *mail.Message) error { return nil }
			if worked, err := router.ProcessOne(ctx, db, handle); err != nil || !worked {
				t.Fatal(worked, err)
			}
			tx, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer testdb.Rollback(t, tx)
			if n, purgeErr := Purge(ctx, tx, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)); purgeErr != nil || n != 1 {
				t.Fatal(n, purgeErr)
			}
			conn, err := db.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Release()
			pid := int32(conn.Conn().PgConn().PID())
			var fresh bool
			var receiveErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				fresh, receiveErr = Receive(ctx, conn, raw)
			}()
			defer func() { cancel(); <-done }()
			testdb.WaitForBlock(t, ctx, tx, pid, done)
			commit := outcome == "commit"
			if commit {
				err = tx.Commit(ctx)
			} else {
				err = tx.Rollback(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			<-done
			if receiveErr != nil || fresh != commit {
				t.Fatal(fresh, receiveErr)
			}
			if worked, processOneErr := router.ProcessOne(ctx, db, handle); processOneErr != nil || worked != commit {
				t.Fatal(worked, processOneErr)
			}
			var receipts, jobs int
			err = db.QueryRow(ctx, `SELECT count(*), (SELECT count(*) FROM grail_jobs.pending)
				FROM grail_mailbox.inbound_emails WHERE status='delivered' AND source=$1`, raw).Scan(&receipts, &jobs)
			if err != nil || receipts != 1 || jobs != 0 {
				t.Fatal(receipts, jobs, err)
			}
		})
	}
}

// The terminal callback runs after the handler has rolled back. If the
// callback also fails, only the operator may release the parked job.
func TestTerminalRecovery(t *testing.T) {
	router := Router{Attempts: 2, Wait: job.Fixed(0, 0)}
	for _, tc := range []struct {
		fault   string
		cause   error
		final   string
		effects int
	}{
		{"bounced", ErrBounce, "bounced", 0},
		{"failed", errors.New("handler unavailable"), "delivered", 1},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), database(t)
			if _, err := db.Exec(ctx, `
				CREATE TABLE effects(id int);
				ALTER TABLE grail_mailbox.inbound_emails ADD CONSTRAINT terminal_fault
				CHECK (status NOT IN ('bounced', 'failed'))`); err != nil {
				t.Fatal(err)
			}
			raw := []byte("To: ada@example.org\r\n\r\nhello")
			if fresh, err := Receive(ctx, db, raw); err != nil || !fresh {
				t.Fatal(fresh, err)
			}
			cause := tc.cause
			handle := func(ctx context.Context, tx pgx.Tx, _ *mail.Message) error {
				if _, err := tx.Exec(ctx, "INSERT INTO effects VALUES(1)"); err != nil {
					return err
				}
				return cause
			}
			if tc.fault == "failed" {
				if worked, err := router.ProcessOne(ctx, db, handle); !worked || !errors.Is(err, cause) {
					t.Fatal(worked, err)
				}
			}
			worked, err := router.ProcessOne(ctx, db, handle)
			if !worked || !errors.Is(err, cause) || !record.Constraint(err, record.CheckViolation, "terminal_fault") {
				t.Fatal(worked, err)
			}
			admin := route.Admin()
			failures, err := admin.Failures(ctx, db, 0, 2)
			if err != nil || len(failures) != 1 || !strings.Contains(failures[0].LastError, "terminal_fault") {
				t.Fatal(failures, err)
			}
			if n, purgeErr := Purge(ctx, db, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)); purgeErr != nil || n != 0 {
				t.Fatal(n, purgeErr)
			}
			if fresh, receiveErr := Receive(ctx, db, raw); receiveErr != nil || fresh {
				t.Fatal(fresh, receiveErr)
			}
			if worked, processOneErr := router.ProcessOne(ctx, db, handle); worked || processOneErr != nil {
				t.Fatal(worked, processOneErr)
			}
			if _, execErr := db.Exec(ctx, "ALTER TABLE grail_mailbox.inbound_emails DROP CONSTRAINT terminal_fault"); execErr != nil {
				t.Fatal(execErr)
			}
			if n, retryErr := admin.Retry(ctx, db, failures[0].ID); n != 1 || retryErr != nil {
				t.Fatal(n, retryErr)
			}
			if tc.fault == "failed" {
				cause = nil // the handler has recovered along with the database
			}
			if worked, processOneErr := router.ProcessOne(ctx, db, handle); !worked || processOneErr != nil {
				t.Fatal(worked, processOneErr)
			}
			var got string
			var effects, jobs int
			err = db.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM effects),
				(SELECT count(*) FROM grail_jobs.pending) FROM grail_mailbox.inbound_emails WHERE source=$1`, raw).Scan(&got, &effects, &jobs)
			if err != nil || got != tc.final || jobs != 0 || effects != tc.effects {
				t.Fatal(got, effects, jobs, err)
			}
		})
	}
}
