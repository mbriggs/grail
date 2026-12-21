package pg_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// Each client owns a session-local table. Compare the rows after a
// keyed update, a filtered touch, recounts and grouped adjustments.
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
popular = Tally.joins(:notes).group(:id).having("COUNT(*) > 1").order(:id).limit(1)
popular.update_counters(likes: 7)
snapshot
popular.touch_all(time: Time.utc(2023, 1, 1))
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
		UpdatedAt      *time.Time `db:"updated_at"`
		ID             int64
		Likes, Replies int64
		LockVersion    int64 `db:"lock_version"`
	}
	store := pgStore[tally]("", "tallies", []string{"id"}, []string{"likes", "replies", "updated_at"}, []string{"updated_at"}).WithLockVersion()
	likes := arel.NumericColumn[*tally, int64, int64, int64]("likes")
	replies := arel.NumericColumn[*tally, int64, int64, int64]("replies")
	stamp := arel.Column[*tally, time.Time]("updated_at")
	first, err := store.UpdateCounters(ctx, pgdb.Wrap(db), []any{1}, record.Add(likes, 3), record.Add(replies, -1))
	if err != nil {
		t.Fatal(err)
	}
	scope := store.Table().Where(arel.Column[*tally, int64]("id").Eq(1))
	rows, err := store.UpdateCountersWhere(ctx, pgdb.Wrap(db), scope, record.Add(likes, -2), record.Touch(stamp))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	type note struct {
		ID      int64
		TallyID int64 `db:"tally_id"`
		Visible bool
	}
	notes := record.NewAssociation[tally]("Tally.Notes", pgRelation[note]("", "notes"), []string{"tally_id"}, nil, nil).
		WithParentKeys([]string{"id"}).Where(arel.Column[*note, bool]("visible").Eq(true))
	_, err = db.Exec(ctx, `CREATE TEMPORARY TABLE notes (id bigint PRIMARY KEY, tally_id bigint, visible boolean);
		INSERT INTO notes VALUES(1,1,true),(2,1,true),(3,1,false),(4,NULL,true)`)
	if err != nil {
		t.Fatal(err)
	}
	recount := record.Recount(replies, notes)
	third, err := store.UpdateCounters(ctx, pgdb.Wrap(db), []any{1}, recount)
	if err != nil {
		t.Fatal(err)
	}
	store = store.WithBatchSchema(&record.BatchSchema[tally]{
		Keys:    []record.BatchKey{{Columns: []string{"id"}, Primary: true}},
		Columns: map[string]func(*tally) any{"id": func(r *tally) any { return r.ID }},
	})
	id := arel.Column[*tally, int64]("id")
	popular := store.Table().Join(notes.Join("visible_notes")).GroupBy(id).Having(arel.Count[*tally]().Gt(1)).Order(id.Asc()).Limit(1)
	adjusted, err := store.UpdateCountersWhere(ctx, pgdb.Wrap(db), popular, record.Add(likes, 7))
	if err != nil || len(adjusted) != 1 {
		t.Fatal(adjusted, err)
	}
	at := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	touched, err := store.TouchWhere(ctx, pgdb.Wrap(db), popular, record.TouchOptions[tally]{Time: &at})
	if err != nil || len(touched) != 1 || touched[0].UpdatedAt == nil || !touched[0].UpdatedAt.Equal(at) {
		t.Fatal(touched, err)
	}
	if _, execErr := db.Exec(ctx, "DELETE FROM notes"); execErr != nil {
		t.Fatal(execErr)
	}
	fourth, err := store.UpdateCounters(ctx, pgdb.Wrap(db), []any{1}, recount, record.Touch(stamp))
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	for _, r := range []tally{first, rows[0], third, adjusted[0], touched[0], fourth} {
		if err := json.NewEncoder(&got).Encode([]any{r.Likes, r.Replies, r.LockVersion, r.UpdatedAt != nil}); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("Rails %sGrail %s", want, got.String())
	}
}

func railsComparison(t *testing.T, script string, env ...string) (*pgx.Conn, []byte) {
	t.Helper()
	ctx := t.Context()
	if os.Getenv("GRAIL_TEST_URL") == "" {
		t.Skip("set GRAIL_TEST_URL for live Active Record comparison")
	}
	pool := testdb.Postgres(t)
	// Keep the Go half live on ordinary PostgreSQL runs. External runs
	// always execute Ruby and verify the recorded result as well.
	recorded, readErr := os.ReadFile(filepath.Join("testdata", "rails", t.Name()+".out"))
	// These comparisons exchange randomized ciphertext with a live Ruby process.
	liveOnly := t.Name() == "TestRailsEncryptedAttribute" || t.Name() == "TestRailsEncryptedCutover"
	if readErr != nil && !(liveOnly && os.IsNotExist(readErr)) {
		t.Fatal(readErr)
	}
	want := recorded
	if os.Getenv("GRAIL_RAILS_ROOT") != "" || readErr != nil {
		root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
		connURL := pool.Config().ConnString()
		cmd := testcases.Ruby(ctx, "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activemodel/lib"), "-I"+filepath.Join(root, "activerecord/lib"), "-e", `
require "active_record"
require "json"
require "pg"
options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
`+script)
		cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+connURL)
		cmd.Env = append(cmd.Env, env...)
		var err error
		want, err = cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(want))
		}
		if readErr == nil && !bytes.Equal(want, recorded) {
			t.Fatalf("recorded Rails output %s, live %s", recorded, want)
		}
	}
	acquired, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(acquired.Release)
	return acquired.Conn(), want
}
