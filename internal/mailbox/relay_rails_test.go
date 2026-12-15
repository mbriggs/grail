package mailbox

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"grail/internal/testdb"
	"grail/job"
)

func TestRailsRelay(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for the Action Mailbox relay comparison")
	}
	ctx, db := t.Context(), testdb.Postgres(t, job.Migrations())
	if _, err := db.Exec(ctx, Schema); err != nil {
		t.Fatal(err)
	}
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
	var input [][]any
	var statuses []int
	post := func(password, kind string, source []byte) {
		r := httptest.NewRequest("POST", "https://example.org/", bytes.NewReader(source))
		if password != "" {
			r.SetBasicAuth("actionmailbox", password)
		}
		r.Header.Set("Content-Type", kind)
		input = append(input, []any{r.Header.Get("Authorization"), kind, source})
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, r)
		statuses = append(statuses, w.Code)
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
	var args []string
	for _, path := range []string{
		"activesupport/lib", "activemodel/lib", "activerecord/lib", "actionpack/lib",
		"actionview/lib", "activejob/lib", "actionmailbox/lib", "actionmailbox/app/controllers",
		"actionmailbox/app/jobs", "actionmailbox/app/models",
	} {
		args = append(args, "-I"+filepath.Join(root, path))
	}
	cmd := exec.CommandContext(ctx, "ruby", append(args, "testdata/relay.rb")...)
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
	if err := json.Unmarshal(out, &rails); err != nil {
		t.Fatal(err)
	}
	var stored [][]byte
	var jobs int
	err = db.QueryRow(ctx, `SELECT array_agg(r.source ORDER BY j.id), count(j.id)
		FROM inbound_emails r FULL JOIN grail_jobs.pending j ON j.payload=to_jsonb(r.id)
		AND j.queue=$1 AND r.status='pending'`, string(route)).Scan(&stored, &jobs)
	equal := func(a, b [][]byte) bool { return slices.EqualFunc(a, b, bytes.Equal) }
	if err != nil || !slices.Equal(statuses, rails.Statuses) || !equal(stored, sources) || !equal(stored, rails.Sources) || jobs != len(sources) {
		t.Fatalf("Grail %v receipts=%d jobs=%d, Rails %v receipts=%d: %v", statuses, len(stored), jobs, rails.Statuses, len(rails.Sources), err)
	}
}
