//go:build !grail_sqlite

package chat

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
)

func TestRailsPermalink(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	url := os.Getenv("GRAIL_TEST_URL")
	if url == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	ctx := t.Context()
	pg := testdb.Postgres(t, url)
	if _, err := pg.Exec(ctx, `
CREATE TABLE users(id integer PRIMARY KEY);
INSERT INTO users VALUES(1),(2);
CREATE TABLE messages(id integer PRIMARY KEY, room_id integer, creator_id integer, body text, client_message_id text, created_at integer);
CREATE TABLE boosts(id integer PRIMARY KEY, message_id integer, booster_id integer, content text, created_at integer);
`+permalinkRows); err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(ctx, "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/permalink.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+pg.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var want [][]int64
	if err := json.Unmarshal(out, &want); err != nil || len(want) != 81 {
		t.Fatal(err, len(want))
	}
	for i, got := range permalinkWindow(t) {
		if !slices.Equal(got, want[i]) {
			t.Fatalf("post %d: got %v, Rails %v", i, got, want[i])
		}
	}
}
