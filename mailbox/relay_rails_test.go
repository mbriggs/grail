package mailbox

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestRailsRelay(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx, db := t.Context(), database(t)
	files := filepath.Join(root, "actionmailbox/test/fixtures/files")
	fixture := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(files, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	relay := Relay{DB: db, Password: "secret", MaxBytes: 1 << 20}
	sqliteDB := sqliteMailbox(t)
	sqliteRelay := SQLiteRelay{DB: sqliteDB, Password: relay.Password, MaxBytes: relay.MaxBytes}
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
	welcome := fixture("welcome.eml")
	post("", mime, welcome)
	post("wrong", mime, welcome)
	post("secret", "text/plain", welcome)
	sources := [][]byte{
		welcome,
		fixture("invalid_utf.eml"),
		[]byte("To: ada@example.org\r\n\r\nno id"),
		append(bytes.Clone(welcome), '!'), // Same Message-ID, different checksum.
	}
	for _, source := range sources {
		post("secret", mime, source)
		post("secret", mime, source)
	}
	cmd := exec.CommandContext(ctx, "ruby", append(railsMailboxArgs(root), "testdata/relay.rb")...)
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(data)
	var rails struct {
		Statuses []int
		Sources  [][]byte
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err, stderr.String())
	}
	if decodeErr := json.Unmarshal(out, &rails); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	var stored [][]byte
	var jobs int
	err = db.QueryRow(ctx, `SELECT array_agg(r.source ORDER BY j.id), count(j.id)
		FROM grail_mailbox.inbound_emails r FULL JOIN grail_jobs.pending j ON j.payload=to_jsonb(r.id)
		AND j.queue=$1 AND r.status='pending'`, string(route)).Scan(&stored, &jobs)
	equal := func(a, b [][]byte) bool { return slices.EqualFunc(a, b, bytes.Equal) }
	if err != nil || !slices.Equal(statuses, rails.Statuses) || !equal(stored, sources) || !equal(stored, rails.Sources) || jobs != len(sources) {
		t.Fatalf("Grail %v receipts=%d jobs=%d, Rails %v receipts=%d: %v", statuses, len(stored), jobs, rails.Statuses, len(rails.Sources), err)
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
	if err := rows.Err(); err != nil || !equal(sqliteSources, rails.Sources) {
		t.Fatal("SQLite source or job mismatch", len(sqliteSources), err)
	}

	router := Router{}
	for i, want := range rails.Sources {
		calls := 0
		check := func(ctx context.Context) error {
			calls++
			receipt, ok := Current(ctx)
			if !ok || receipt.ID <= 0 || !bytes.Equal(receipt.Source(), want) {
				t.Errorf("source %d differs from Action Mailbox", i)
			}
			return nil
		}
		if worked, err := router.ProcessOne(ctx, db, func(ctx context.Context, _ pgx.Tx, _ *mail.Message) error { return check(ctx) }); !worked || err != nil {
			t.Fatal(i, worked, err)
		}
		if worked, err := router.ProcessOneSQLite(ctx, sqliteDB, func(ctx context.Context, _ *sqlite.Tx, _ *mail.Message) error { return check(ctx) }); !worked || err != nil {
			t.Fatal(i, worked, err)
		}
		if calls != 2 {
			t.Fatalf("source %d reached %d handlers", i, calls)
		}
	}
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
