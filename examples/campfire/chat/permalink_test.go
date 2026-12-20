package chat

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
)

// Mirror grail_room_routes_test.rb with IDs running backwards in time.
// Boost the first and last visible messages and their excluded neighbors.
const permalinkRows = `
WITH RECURSIVE posts(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM posts WHERE i<84)
INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
SELECT 85-i,1,1+i%2,'Post '||i,'client-'||i,i FROM posts;
INSERT INTO boosts(id,message_id,booster_id,content,created_at)
SELECT id*2, id, 2, 'Hi', 2 FROM messages WHERE id IN (2,3,43,83,84)
UNION ALL
SELECT id*2+1, id, 1, 'Hi', 1 FROM messages WHERE id IN (2,3,43,83,84);`

func permalinkWindow(t *testing.T) [][]int64 {
	t.Helper()
	db, _ := presenceDB(t)
	if _, err := db.ExecContext(t.Context(), permalinkRows); err != nil {
		t.Fatal(err)
	}
	h := History{Viewer: 1, Room: 1, Around: []int64{43}}
	reader, count := testdb.SQLiteQueries(t, db)
	posts, err := h.Page(t.Context(), reader)
	if calls := count(); err != nil || len(posts) != 81 || calls != 4+snapshotPragmas {
		t.Fatalf("got %d posts in %d calls including BEGIN and COMMIT: %v", len(posts), calls, err)
	}
	rows := make([][]int64, len(posts))
	for i, post := range posts {
		rows[i] = []int64{post.ID, post.CreatorID}
		for _, boost := range post.Boosts {
			rows[i] = append(rows[i], boost.ID, boost.BoosterID)
		}
	}
	return rows
}

func TestPermalinkWindow(t *testing.T) {
	for i, row := range permalinkWindow(t) {
		id := int64(83 - i)
		want := []int64{id, 1 + int64(i%2)}
		if i == 0 || i == 40 || i == 80 {
			want = append(want, id*2+1, 1, id*2, 2)
		}
		if !slices.Equal(row, want) {
			t.Fatalf("post %d: got %v, want %v", i, row, want)
		}
	}
}

// Rails Campfire compares timestamps alone and returns just the anchor.
// Campfire on Grail breaks ties by ID so adjacent messages stay reachable.
func TestTiedPermalink(t *testing.T) {
	db, _ := presenceDB(t)
	_, err := db.ExecContext(t.Context(), `WITH RECURSIVE posts(i) AS (
 VALUES(1) UNION ALL SELECT i+1 FROM posts WHERE i<4001)
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 SELECT i,1,1,'Post '||i,'tie-'||i,1 FROM posts`)
	if err != nil {
		t.Fatal(err)
	}
	reader, count := testdb.SQLiteQueries(t, db)
	h := History{Viewer: 1, Room: 1, Around: []int64{2001}}
	posts, err := h.Page(t.Context(), reader)
	if calls := count(); err != nil || len(posts) != 81 || calls != 4+snapshotPragmas {
		t.Fatalf("got %d posts in %d calls including BEGIN and COMMIT: %v", len(posts), calls, err)
	}
	for i, post := range posts {
		if want := int64(1961 + i); post.ID != want {
			t.Fatalf("post %d: got %d, want %d", i, post.ID, want)
		}
	}
}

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
	cmd := exec.CommandContext(ctx, "ruby", "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "testdata/permalink.rb")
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
