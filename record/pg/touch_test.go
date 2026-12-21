package pg_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestRailsTouch(t *testing.T) {
	ctx := t.Context()
	db, want := railsComparison(t, `
class Visit < ActiveRecord::Base; end
db = ActiveRecord::Base.connection
db.execute("CREATE TEMPORARY TABLE visits(id bigint PRIMARY KEY, updated_at timestamptz, seen_at timestamptz, lock_version bigint NOT NULL DEFAULT 0)")
db.execute("INSERT INTO visits(id) VALUES(1),(2)")
def snapshot
  puts JSON.generate(Visit.order(:id).map { |v| [v.id, v.updated_at.to_i, v.seen_at.to_i, v.lock_version] })
end
stale = Visit.find(1)
Visit.find(1).touch(:seen_at, time: Time.at(100))
snapshot
Visit.where(id: [1,2]).touch_all(time: Time.at(200))
snapshot
ActiveRecord::Locking::Optimistic.preserve_lock_version_on_touch { stale.touch(time: Time.at(300)) }
snapshot
ActiveRecord::Locking::Optimistic.preserve_lock_version_on_touch { Visit.find(1).touch(time: Time.at(400)) }
snapshot
`)
	_, err := db.Exec(ctx, `CREATE TEMPORARY TABLE visits(id bigint PRIMARY KEY, updated_at timestamptz, seen_at timestamptz, lock_version bigint NOT NULL DEFAULT 0);
	INSERT INTO visits(id) VALUES(1),(2)`)
	if err != nil {
		t.Fatal(err)
	}
	type visit struct {
		UpdatedAt   *time.Time `db:"updated_at"`
		SeenAt      *time.Time `db:"seen_at"`
		ID          int64
		LockVersion int64 `db:"lock_version"`
	}
	s := pgStore[visit]("", "visits", []string{"id"}, []string{"updated_at", "seen_at"}, []string{"updated_at"}).WithTouchColumns("updated_at", "seen_at").WithLockVersion()
	id := arel.Column[*visit, int64]("id")
	seen := arel.Column[*visit, time.Time]("seen_at")
	var got bytes.Buffer
	unix := func(v *time.Time) int64 {
		if v == nil {
			return 0
		}
		return v.Unix()
	}
	snapshot := func() {
		t.Helper()
		rows, err := pgRelation[visit]("", "visits").Order(id.Asc()).All(ctx, pgdb.Wrap(db))
		if err != nil {
			t.Fatal(err)
		}
		var records [][]int64
		for _, r := range rows {
			records = append(records, []int64{r.ID, unix(r.UpdatedAt), unix(r.SeenAt), r.LockVersion})
		}
		if err := json.NewEncoder(&got).Encode(records); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Unix(100, 0)
	keys := []any{1, 0}
	if _, err := s.TouchFields(ctx, pgdb.Wrap(db), keys, record.TouchOptions[visit]{Time: &at, Columns: record.Timestamps[visit]{seen}}); err != nil {
		t.Fatal(err)
	}
	snapshot()
	at = time.Unix(200, 0)
	if _, err := s.TouchWhere(ctx, pgdb.Wrap(db), s.Table().Where(id.In(1, 2)), record.TouchOptions[visit]{Time: &at}); err != nil {
		t.Fatal(err)
	}
	snapshot()
	at = time.Unix(300, 0)
	preserve := record.TouchOptions[visit]{Time: &at, PreserveLockVersion: true}
	if _, err := s.TouchFields(ctx, pgdb.Wrap(db), keys, preserve); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	snapshot()
	at = time.Unix(400, 0)
	if _, err := s.TouchFields(ctx, pgdb.Wrap(db), []any{1, 2}, preserve); err != nil {
		t.Fatal(err)
	}
	snapshot()
	if _, err := s.Touch(ctx, pgdb.Wrap(db), keys...); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("Rails %sGrail %s", want, got.String())
	}
}

func TestTouchValidation(t *testing.T) {
	s := pgStore[book]("public", "books", []string{"id"}, []string{"id", "name", "updated_at"}, []string{"updated_at"}).WithTouchColumns("updated_at").WithLockVersion()
	s = s.WithDateColumns("updated_at")
	if _, err := s.Touch(t.Context(), nil, 1); err == nil {
		t.Fatal("touch omitted optimistic version")
	}
	invalid := record.Timestamps[book]{nil, arel.Column[*book, time.Time]("id"), arel.Column[*book, time.Time]("name"), arel.Column[*book, time.Time]("lock_version")}
	for _, col := range invalid {
		if _, err := s.TouchFields(t.Context(), nil, []any{1, 0}, record.TouchOptions[book]{Columns: record.Timestamps[book]{col}, PreserveLockVersion: true}); err == nil {
			t.Fatal(col)
		}
	}
	opts := record.TouchOptions[book]{}
	if _, err := s.TouchFields(t.Context(), nil, []any{1, 0}, opts, opts); err == nil {
		t.Fatal("duplicate options")
	}
	id := arel.Column[*book, int]("id")
	for _, scope := range []arel.Scope[*book]{nil, s.Table(), s.Table().Where(id.Eq(1)).Limit(1), arel.From[*book]("public", "other").Where(id.Eq(1))} {
		if _, err := s.TouchWhere(t.Context(), nil, scope); err == nil {
			t.Fatal("accepted unsafe scope")
		}
	}
}
