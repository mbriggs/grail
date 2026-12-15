package record_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

func TestRailsTouchLater(t *testing.T) {
	ctx := t.Context()
	db, want := railsComparison(t, `
require "active_support/testing/time_helpers"
include ActiveSupport::Testing::TimeHelpers
class Visit < ActiveRecord::Base; end
db = ActiveRecord::Base.connection
db.execute("CREATE TEMPORARY TABLE visits(id bigint PRIMARY KEY, name text, updated_at timestamptz, seen_at timestamptz, lock_version bigint NOT NULL DEFAULT 0)")
# upsert_all looks up the primary key by schema through the catalog.
Visit.table_name = db.select_value("SELECT pg_my_temp_schema()::regnamespace::text") + ".visits"
db.execute("INSERT INTO visits(id) VALUES(1)")
def snapshot
  v=Visit.find(1)
  puts JSON.generate([v.updated_at.to_i,v.seen_at.to_i,v.lock_version])
end
Visit.transaction do
  v=Visit.find(1)
  travel_to(Time.at(100)) { v.touch_later(:seen_at) }
  travel_to(Time.at(200)) { v.touch_later }
  snapshot
end
snapshot
Visit.transaction do
  v=Visit.find(1)
  travel_to(Time.at(300)) { v.touch_later(:seen_at) }
  v.touch(time: Time.at(400))
  snapshot
end
snapshot
Visit.transaction do
  v=Visit.find(1)
  travel_to(Time.at(500)) { ActiveRecord::Locking::Optimistic.preserve_lock_version_on_touch { v.touch_later(:seen_at) } }
  travel_to(Time.at(600)) { v.touch_later }
end
snapshot
Visit.transaction do
  v=Visit.find(1)
  travel_to(Time.at(700)) { v.touch_later(:seen_at) }
  travel_to(Time.at(800)) { v.update!(name: "changed") }
  snapshot
end
snapshot
v = Visit.find(1)
version = v.lock_version
Visit.transaction do
  travel_to(Time.at(900)) { v.touch_later(:seen_at) }
  Visit.upsert_all([{id: 1, name: "import"}])
end
v.reload
raise "Rails changed its upsert locking policy" unless v.lock_version == version + 1
puts JSON.generate([v.name, v.updated_at.to_i, v.seen_at.to_i])
`)
	_, err := db.Exec(ctx, `CREATE TEMPORARY TABLE visits(id bigint PRIMARY KEY, name text, updated_at timestamptz, seen_at timestamptz, lock_version bigint NOT NULL DEFAULT 0); INSERT INTO visits(id) VALUES(1)`)
	if err != nil {
		t.Fatal(err)
	}
	type visit struct {
		ID          int64
		Name        *string
		UpdatedAt   *time.Time `db:"updated_at"`
		SeenAt      *time.Time `db:"seen_at"`
		LockVersion int64      `db:"lock_version"`
	}
	s := record.NewStore[visit]("", "visits", []string{"id"}, []string{"id", "updated_at", "seen_at", "name"}, []string{"updated_at"}).
		WithLockVersion().WithTouchKey(func(v *visit) []any { return []any{v.ID} })
	seen := arel.Column[*visit, time.Time]("seen_at")
	var got bytes.Buffer
	snapshot := func(d record.DB) error {
		v, err := s.Find(ctx, d, 1)
		if err != nil {
			return err
		}
		var times [3]int64
		if v.UpdatedAt != nil {
			times[0] = v.UpdatedAt.Unix()
		}
		if v.SeenAt != nil {
			times[1] = v.SeenAt.Unix()
		}
		times[2] = v.LockVersion
		return json.NewEncoder(&got).Encode(times)
	}
	for i := range 2 {
		err := record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
			keys := []any{1, i}
			at := time.Unix(int64(100+200*i), 0)
			opts := record.TouchOptions[visit]{Time: &at, Columns: record.Timestamps[visit]{seen}}
			if err := s.TouchLater(ctx, tx, keys, opts); err != nil {
				return err
			}
			at = at.Add(100 * time.Second)
			opts.Columns = nil
			if i == 0 {
				if err := s.TouchLater(ctx, tx, keys, opts); err != nil {
					return err
				}
			} else if _, err := s.TouchFields(ctx, tx, keys, opts); err != nil {
				return err
			}
			return snapshot(tx)
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := snapshot(db); err != nil {
			t.Fatal(err)
		}
	}
	keys := []any{1, 2}
	at := time.Unix(500, 0)
	err = record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		if err := s.TouchLater(ctx, tx, keys, record.TouchOptions[visit]{Time: &at, Columns: record.Timestamps[visit]{seen}, PreserveLockVersion: true}); err != nil {
			return err
		}
		at = time.Unix(600, 0)
		return s.TouchLater(ctx, tx, keys, record.TouchOptions[visit]{Time: &at})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := snapshot(db); err != nil {
		t.Fatal(err)
	}
	err = record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		at = time.Unix(700, 0)
		if err := s.TouchLater(ctx, tx, keys, record.TouchOptions[visit]{Time: &at, Columns: record.Timestamps[visit]{seen}}); err != nil {
			return err
		}
		if _, err := s.Update(ctx, tx, keys, arel.Column[*visit, string]("name").Set("changed"), arel.Column[*visit, time.Time]("updated_at").Set(time.Unix(800, 0))); err != nil {
			return err
		}
		return snapshot(tx)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := snapshot(db); err != nil {
		t.Fatal(err)
	}
	before, err := s.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	err = record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		at := time.Unix(900, 0)
		opts := record.TouchOptions[visit]{Time: &at, Columns: record.Timestamps[visit]{seen}}
		if err := s.TouchLater(ctx, tx, []any{before.ID, before.LockVersion}, opts); err != nil {
			return err
		}
		row := record.Row[visit]{arel.Column[*visit, int64]("id").Set(1), arel.Column[*visit, string]("name").Set("import")}
		_, err := s.UpsertAll(ctx, tx, []record.Row[visit]{row}, record.UpsertOptions[visit]{})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// Compare the same visible data. Grail advances once for each write.
	v, err := s.Find(ctx, db, 1)
	if err != nil || v.LockVersion != before.LockVersion+2 || v.UpdatedAt == nil || v.SeenAt == nil {
		t.Fatal(v, err)
	}
	if err := json.NewEncoder(&got).Encode([]any{v.Name, v.UpdatedAt.Unix(), v.SeenAt.Unix()}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("Rails %sGrail %s", want, got.String())
	}
}
