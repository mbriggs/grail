package view_test

import (
	"database/sql"
	"errors"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/view"
	_ "modernc.org/sqlite"
)

type textStore struct {
	t      *testing.T
	db     *sql.DB
	writes int
}

func (s *textStore) Get(key string) (template.HTML, bool) {
	var body string
	err := s.db.QueryRowContext(s.t.Context(), "SELECT body FROM fragments WHERE key=?", key).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	if err != nil {
		s.t.Fatal(err)
	}
	// #nosec G203 -- The private fixture stores only the rendered HTML passed to Set.
	return template.HTML(body), true
}
func (s *textStore) Set(key string, body template.HTML, _ time.Duration) bool {
	if _, err := s.db.ExecContext(s.t.Context(), "INSERT INTO fragments VALUES(?,?)", key, string(body)); err != nil {
		s.t.Fatal(err)
	}
	s.writes++
	return true
}

func TestFragmentReplicas(t *testing.T) {
	const env = "GRAIL_TEST_FRAGMENT_DB"
	path := os.Getenv(env)
	child := path != ""
	if !child {
		path = filepath.Join(t.TempDir(), "shared.sqlite")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	if !child {
		if _, execErr := db.ExecContext(t.Context(), `CREATE TABLE fragments(key TEXT PRIMARY KEY CHECK(length(key)=length(CAST(key AS BLOB)) AND key NOT GLOB '*[^a-zA-Z0-9_-]*'), body TEXT NOT NULL)`); execErr != nil {
			t.Fatal(execErr)
		}
	}
	store := &textStore{t: t, db: db}
	set, err := view.Load(labelFiles(), label)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"a", "b"} {
		got, err := label.Cached(set.Snapshot(), store, strings.Repeat("\x00\xff", 128)+value, value)
		if err != nil || string(got) != "<b>"+value+"</b>" {
			t.Fatal(got, err)
		}
	}
	if child {
		if store.writes != 0 {
			t.Fatalf("second process missed %d entries", store.writes)
		}
		return
	}
	if store.writes != 2 {
		t.Fatal(store.writes)
	}
	cmd := testcases.Reexec(t.Context(), "-test.v", "-test.run=^TestFragmentReplicas$")
	cmd.Env = append(os.Environ(), env+"="+path)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: TestFragmentReplicas ") {
		t.Fatalf("%v: %s", err, out)
	}
}
