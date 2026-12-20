package record_test

import (
	"bytes"
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// Two independent readers, one committed rename, then a second save.
// Exercise the store operations a generated revision would use.
type revisionItem struct {
	Name        string
	ID          int64
	Stock       int64
	LockVersion int64 `db:"lock_version"`
}

const revisionColumns = " primary key, name text not null, stock integer not null, lock_version integer not null default 0)"

func TestRevisionWrites(t *testing.T) {
	runCase := testcases.Expect(t, 2)
	keys, writable := []string{"id"}, []string{"name", "stock"}
	runCase("postgres", func(t *testing.T) {
		db := testdb.Postgres(t)
		if _, err := db.Exec(t.Context(), "CREATE TABLE revision_items(id bigserial"+revisionColumns); err != nil {
			t.Fatal(err)
		}
		checkRevisionWrites(t, record.DB(db), record.NewStore[revisionItem]("", "revision_items", keys, writable, nil))
	})
	runCase("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(t.Context(), "CREATE TABLE revision_items(id integer"+revisionColumns); err != nil {
			t.Fatal(err)
		}
		q := sqlite.From("", "revision_items", []string{"id", "name", "stock", "lock_version"}, func(i *revisionItem) []any {
			return []any{&i.ID, &i.Name, &i.Stock, &i.LockVersion}
		})
		checkRevisionWrites(t, sqlite.DB(db), sqlite.NewStore("", "revision_items", keys, writable, nil, q))
	})
}

func checkRevisionWrites[D any](t *testing.T, db D, base record.StoreFor[revisionItem, D]) {
	runCase := testcases.Expect(t, 2*4)
	name, stock := arel.Column[*revisionItem, string]("name"), arel.Column[*revisionItem, int64]("stock")
	for _, locked := range []bool{false, true} {
		store, mode := base, "ordinary"
		if locked {
			store, mode = base.WithLockVersion(), "locked"
		}
		for _, action := range []string{"stock", "rename", "revert", "destroy"} {
			runCase(mode+"/"+action, func(t *testing.T) {
				ctx := t.Context()
				a, err := store.Create(ctx, db, name.Set("Tea"), stock.Set(5))
				if err != nil {
					t.Fatal(err)
				}
				b, err := store.Find(ctx, db, a.ID)
				if err != nil || b != a {
					t.Fatal(a, b, err)
				}
				keys := []any{b.ID}
				want := a
				want.Name = "Coffee"
				if locked {
					keys = append(keys, b.LockVersion)
					want.LockVersion++
				}
				first, err := store.Update(ctx, db, keys, name.Set("Coffee"))
				if err != nil || first != want {
					t.Fatal(first, err)
				}
				var fields record.Row[revisionItem]
				switch action {
				case "stock":
					fields = append(fields, stock.Set(10))
				case "rename":
					fields = append(fields, name.Set("Milk"))
				case "revert":
					// The proposal equals the revision again. No assignments.
				}
				var result revisionItem
				if action == "destroy" {
					result, err = store.Destroy(ctx, db, keys...)
				} else {
					result, err = store.Update(ctx, db, keys, fields...)
				}
				if locked {
					if !errors.Is(err, record.ErrStale) {
						t.Fatalf("stale write: %v", err)
					}
				} else {
					switch action {
					case "stock":
						want.Stock = 10
					case "rename":
						want.Name = "Milk"
					}
					if err != nil || result != want {
						t.Fatalf("returned %+v, want %+v: %v", result, want, err)
					}
				}
				got, err := store.Find(ctx, db, b.ID)
				if action == "destroy" && !locked {
					if !errors.Is(err, sql.ErrNoRows) {
						t.Fatal(got, err)
					}
				} else if err != nil || got != want {
					t.Fatalf("stored %+v, want %+v: %v", got, want, err)
				}
			})
		}
	}
}

// In Rails the second object's local attributes can differ from the row.
// A reverted edit performs no write and therefore no optimistic lock check.
func TestRailsRevisionWrites(t *testing.T) {
	_, out := railsComparison(t, `
ActiveRecord::Base.connection.execute("CREATE TEMP TABLE revision_items(id bigserial`+revisionColumns+`")
class RevisionItem < ActiveRecord::Base; end
puts JSON.generate([false,true].flat_map do |locked|
  RevisionItem.lock_optimistically = locked
  [:stock, :rename, :revert, :destroy].map do |action|
    a = RevisionItem.create!(name: "Tea", stock: 5)
    b = RevisionItem.find(a.id)
    a.update!(name: "Coffee")
    b.stock = 10 if action == :stock
    b.name = "Milk" if [:rename, :revert].include?(action)
    b.name = "Tea" if action == :revert
    begin
      action == :destroy ? b.destroy! : b.save!
      status = b.destroyed? ? "deleted" : b.saved_changes.keys.sort
    rescue ActiveRecord::StaleObjectError
      status = "stale"
    end
    [status, b.name, RevisionItem.where(id: a.id).pick(:name, :stock, :lock_version)]
  end
end)
`)
	const want = `[` +
		`[["stock"],"Tea",["Coffee",10,0]],` +
		`[["name"],"Milk",["Milk",5,0]],` +
		`[[],"Tea",["Coffee",5,0]],` +
		`["deleted","Tea",null],` +
		`["stale","Tea",["Coffee",5,1]],` +
		`["stale","Milk",["Coffee",5,1]],` +
		`[[],"Tea",["Coffee",5,1]],` +
		`["stale","Tea",["Coffee",5,1]]]`
	if string(bytes.TrimSpace(out)) != want {
		t.Fatalf("Rails revision histories: %s", out)
	}
}
