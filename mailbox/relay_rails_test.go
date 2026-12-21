package mailbox

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

type relayTrace struct {
	Statuses []int
	Sources  [][]byte
}

func TestRelayHistory(t *testing.T) {
	welcome := []byte("Message-ID: <welcome@shop.test>\r\nTo: user@shop.test\r\n\r\nHello")
	invalid := []byte("Message-ID: <bytes@shop.test>\r\nTo: user@shop.test\r\n\r\n\xff")
	exerciseRelay(t, welcome, invalid)
}

func TestRailsRelay(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	files, err := os.OpenRoot(filepath.Join(root, "actionmailbox/test/fixtures/files"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, files)
	fixture := func(name string) []byte {
		t.Helper()
		data, readErr := files.ReadFile(name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return data
	}
	dsn, input, got := exerciseRelay(t, fixture("welcome.eml"), fixture("invalid_utf.eml"))
	cmd := testcases.Ruby(t.Context(), append(railsMailboxArgs(root), "testdata/relay.rb")...)
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+dsn)
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(data)
	var rails relayTrace
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err, stderr.String())
	}
	if decodeErr := json.Unmarshal(out, &rails); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if !slices.Equal(got.Statuses, rails.Statuses) || !slices.EqualFunc(got.Sources, rails.Sources, bytes.Equal) {
		t.Fatalf("Grail %v receipts=%d, Rails %v receipts=%d", got.Statuses, len(got.Sources), rails.Statuses, len(rails.Sources))
	}
}

func exerciseRelay(t *testing.T, welcome, invalid []byte) (string, [][]any, relayTrace) {
	t.Helper()
	ctx, db := t.Context(), database(t)
	relay := Relay{DB: pg.Wrap(db), Password: "secret", MaxBytes: 1 << 20}
	sqliteDB := sqliteMailbox(t)
	sqliteRelay := Relay{DB: sqlite.Wrap(sqliteDB), Password: relay.Password, MaxBytes: relay.MaxBytes}
	var input [][]any
	var statuses []int
	post := func(password, kind string, source []byte) {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "https://example.org/", bytes.NewReader(source))
		if password != "" {
			r.SetBasicAuth("actionmailbox", password)
		}
		r.Header.Set("Content-Type", kind)
		input = append(input, []any{r.Header.Get("Authorization"), kind, source})
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, r)
		statuses = append(statuses, w.Code)
		r.Body = io.NopCloser(bytes.NewReader(source))
		sw := httptest.NewRecorder()
		sqliteRelay.ServeHTTP(sw, r)
		if sw.Code != w.Code {
			t.Fatalf("SQLite %d PostgreSQL %d", sw.Code, w.Code)
		}
	}
	const mime = "message/rfc822"
	post("", mime, welcome)
	post("wrong", mime, welcome)
	post("secret", "text/plain", welcome)
	sources := [][]byte{
		welcome,
		invalid,
		[]byte("To: ada@example.org\r\n\r\nno id"),
		append(bytes.Clone(welcome), '!'), // Same Message-ID, different checksum.
	}
	for _, source := range sources {
		post("secret", mime, source)
		post("secret", mime, source)
	}
	wantStatuses := []int{401, 401, 415}
	for range sources {
		wantStatuses = append(wantStatuses, 204, 204)
	}
	if !slices.Equal(statuses, wantStatuses) {
		t.Fatalf("relay returned %v, want %v", statuses, wantStatuses)
	}
	var stored [][]byte
	var jobs int
	err := db.QueryRow(ctx, `SELECT array_agg(r.source ORDER BY j.id), count(j.id)
		FROM grail_mailbox.inbound_emails r FULL JOIN grail_jobs.pending j ON j.payload=to_jsonb(r.id)
		AND j.queue=$1 AND r.status='pending'`, string(route)).Scan(&stored, &jobs)
	equal := func(a, b [][]byte) bool { return slices.EqualFunc(a, b, bytes.Equal) }
	if err != nil || !equal(stored, sources) || jobs != len(sources) {
		t.Fatalf("PostgreSQL receipts=%d jobs=%d, want %d: %v", len(stored), jobs, len(sources), err)
	}
	rows, err := sqliteDB.QueryContext(ctx, `SELECT r.source FROM grail_mailbox_inbound_emails r
 FULL JOIN grail_jobs_pending j ON CAST(j.payload AS TEXT)=CAST(r.id AS TEXT)
 AND j.queue=? AND r.status='pending' ORDER BY j.id`, string(route))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	var sqliteSources [][]byte
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		sqliteSources = append(sqliteSources, raw)
	}
	if err := rows.Err(); err != nil || !equal(sqliteSources, sources) {
		t.Fatal("SQLite source or job mismatch", len(sqliteSources), err)
	}

	router := Router{}
	for i, want := range sources {
		calls := 0
		check := func(ctx context.Context) error {
			calls++
			receipt, ok := Current(ctx)
			if !ok || receipt.ID <= 0 || !bytes.Equal(receipt.Source(), want) {
				t.Errorf("source %d differs from the submitted message", i)
			}
			return nil
		}
		if worked, err := router.ProcessOne(ctx, pg.Wrap(db), func(ctx context.Context, _ record.Tx, _ *mail.Message) error { return check(ctx) }); !worked || err != nil {
			t.Fatal(i, worked, err)
		}
		if worked, err := router.ProcessOne(ctx, sqlite.Wrap(sqliteDB), func(ctx context.Context, _ record.Tx, _ *mail.Message) error { return check(ctx) }); !worked || err != nil {
			t.Fatal(i, worked, err)
		}
		if calls != 2 {
			t.Fatalf("source %d reached %d handlers", i, calls)
		}
	}
	return db.Config().ConnString(), input, relayTrace{Statuses: statuses, Sources: stored}
}

func railsMailboxArgs(root string) []string {
	var args []string
	for _, path := range []string{
		"activesupport/lib", "activemodel/lib", "activerecord/lib", "actionpack/lib",
		"actionmailer/lib", "actionview/lib", "activejob/lib", "actionmailbox/lib", "actionmailbox/app/controllers",
		"actionmailbox/app/jobs", "actionmailbox/app/models",
	} {
		args = append(args, "-I"+filepath.Join(root, path))
	}
	return args
}
