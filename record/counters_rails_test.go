package record_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/arel"
	"grail/internal/testdb"
	"grail/record"
)

// Each client owns a session-local table. Compare the rows after a
// keyed update, a filtered touch, a scoped recount and an empty recount.
func TestRailsCounterUpdates(t *testing.T) {
	ctx := t.Context()
	db, want := railsComparison(t, `
class Tally < ActiveRecord::Base
  has_many :notes, -> { where(visible: true) }
end
class Note < ActiveRecord::Base
  belongs_to :tally, counter_cache: :replies
end
db = ActiveRecord::Base.connection
db.execute("CREATE TEMPORARY TABLE tallies (id bigint PRIMARY KEY, likes bigint, replies bigint, lock_version bigint NOT NULL DEFAULT 0, updated_at timestamptz)")
db.execute("INSERT INTO tallies(id) VALUES(1)")
def snapshot
  row = Tally.find(1)
  puts JSON.generate([row.likes, row.replies, row.lock_version, row.updated_at != nil])
end
Tally.update_counters(1, likes: 3, replies: -1)
snapshot
Tally.where(id: 1).update_counters(likes: -2, touch: true)
snapshot
db.execute("CREATE TEMPORARY TABLE notes (id bigint PRIMARY KEY, tally_id bigint, visible boolean)")
db.execute("INSERT INTO notes VALUES(1,1,true),(2,1,true),(3,1,false),(4,NULL,true)")
Tally.reset_counters(1, :notes)
snapshot
db.execute("DELETE FROM notes")
Tally.reset_counters(1, :notes, touch: true)
snapshot
`)
	_, err := db.Exec(ctx, `CREATE TEMPORARY TABLE tallies (id bigint PRIMARY KEY, likes bigint, replies bigint, lock_version bigint NOT NULL DEFAULT 0, updated_at timestamptz);
	INSERT INTO tallies(id) VALUES(1)`)
	if err != nil {
		t.Fatal(err)
	}
	type tally struct {
		ID             int64
		Likes, Replies int64
		LockVersion    int64      `db:"lock_version"`
		UpdatedAt      *time.Time `db:"updated_at"`
	}
	store := record.NewStore[tally]("", "tallies", []string{"id"}, []string{"likes", "replies", "updated_at"}, []string{"updated_at"}).WithLockVersion()
	likes := arel.NumericColumn[tally, int64, int64, int64]("likes")
	replies := arel.NumericColumn[tally, int64, int64, int64]("replies")
	stamp := arel.Column[tally, time.Time]("updated_at")
	first, err := store.UpdateCounters(ctx, db, []any{1}, record.Add(likes, 3), record.Add(replies, -1))
	if err != nil {
		t.Fatal(err)
	}
	scope := store.Table().Where(arel.Column[tally, int64]("id").Eq(1))
	rows, err := store.UpdateCountersWhere(ctx, db, scope, record.Add(likes, -2), record.Touch(stamp))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	type note struct{}
	notes := record.NewAssociation[tally]("Tally.Notes", record.From[note]("", "notes"), []string{"tally_id"}, nil, nil).
		WithParentKeys([]string{"id"}).Where(arel.Column[note, bool]("visible").Eq(true))
	_, err = db.Exec(ctx, `CREATE TEMPORARY TABLE notes (id bigint PRIMARY KEY, tally_id bigint, visible boolean);
		INSERT INTO notes VALUES(1,1,true),(2,1,true),(3,1,false),(4,NULL,true)`)
	if err != nil {
		t.Fatal(err)
	}
	recount := record.Recount(replies, notes)
	third, err := store.UpdateCounters(ctx, db, []any{1}, recount)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "DELETE FROM notes"); err != nil {
		t.Fatal(err)
	}
	fourth, err := store.UpdateCounters(ctx, db, []any{1}, recount, record.Touch(stamp))
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	for _, r := range []tally{first, rows[0], third, fourth} {
		if err := json.NewEncoder(&got).Encode([]any{r.Likes, r.Replies, r.LockVersion, r.UpdatedAt != nil}); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("Rails %sGrail %s", want, got.String())
	}
}

func railsComparison(t *testing.T, script string) (*pgx.Conn, []byte) {
	t.Helper()
	ctx := t.Context()
	root, raw := os.Getenv("GRAIL_RAILS_ROOT"), os.Getenv("GRAIL_TEST_URL")
	if root == "" || raw == "" {
		t.Skip("set GRAIL_RAILS_ROOT and GRAIL_TEST_URL for live Active Record comparison")
	}
	pool := testdb.Postgres(t)
	connURL := pool.Config().ConnString()
	cmd := exec.CommandContext(ctx, "ruby", "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activemodel/lib"), "-I"+filepath.Join(root, "activerecord/lib"), "-e", `
require "active_record"
require "json"
require "pg"
options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
`+script)
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+connURL)
	want, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(want))
	}
	acquired, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(acquired.Release)
	return acquired.Conn(), want
}
