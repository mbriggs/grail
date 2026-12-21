package pg_test

import (
	"database/sql"
	"encoding/json"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

const associationWriteSetup = `CREATE TEMPORARY TABLE folders(id bigint PRIMARY KEY);
INSERT INTO folders VALUES (1),(2);
CREATE TEMPORARY TABLE notes(id bigint PRIMARY KEY, folder_id bigint REFERENCES folders,
  visible boolean, title text);
INSERT INTO notes VALUES (1,1,true,'a'),(2,1,false,'b'),(3,2,true,'c'),(4,NULL,true,'d'),(5,1,true,'e')`

var associationWriteSurvivors = []string{"edited", "b", "c", "d"}

// The same association has an owner, a declaration filter and an additional
// caller filter. Keep witnesses that fail each condition separately.
func TestAssociationWrites(t *testing.T) {
	runCase := testcases.Expect(t, 2)
	type folder struct{ ID int64 }
	type note struct{ Title string }
	key := func(f *folder) []arel.Argument { return []arel.Argument{arel.Arg("pg_catalog", "int8", f.ID)} }
	id := arel.Column[*note, int64]("id")
	visible := arel.Column[*note, bool]("visible")
	title := arel.Column[*note, string]("title")
	check := func(t *testing.T, n int64, err error) {
		t.Helper()
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	runCase("SQLite", func(t *testing.T) {
		ctx := t.Context()
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		if _, execErr := db.ExecContext(ctx, associationWriteSetup); execErr != nil {
			t.Fatal(execErr)
		}
		all := sqliteRelation("", "notes", []string{"title"}, func(n *note) []any { return []any{&n.Title} })
		notes := record.NewAssociation("Notes", all, []string{"folder_id"}, key, nil).WithParent("folders", []string{"id"})
		q := notes.Where(visible.Eq(true)).For(&folder{1})
		n, err := q.Where(id.Ne(5)).UpdateAll(ctx, sqlite.Wrap(db), title.Set("edited"))
		check(t, n, err)
		n, err = q.Where(id.Ne(1)).DeleteAll(ctx, sqlite.Wrap(db))
		check(t, n, err)
		got, err := record.Pluck(ctx, sqlite.Wrap(db), title.SelectFrom(all.Order(id.Asc())))
		if err != nil || !slices.Equal(got, associationWriteSurvivors) {
			t.Fatal(got, err)
		}
	})
	runCase("PostgreSQL", func(t *testing.T) {
		ctx := t.Context()
		tx, err := testdb.Postgres(t).Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer testdb.RollbackContext(ctx, t, tx)
		if _, execErr := tx.Exec(ctx, associationWriteSetup); execErr != nil {
			t.Fatal(execErr)
		}
		all := pgRelation[note]("", "notes")
		notes := record.NewAssociation("Notes", all, []string{"folder_id"}, key, nil)
		q := notes.Where(visible.Eq(true)).For(&folder{1})
		n, err := q.Where(id.Ne(5)).UpdateAll(ctx, pgdb.Wrap(tx), title.Set("edited"))
		check(t, n, err)
		n, err = q.Where(id.Ne(1)).DeleteAll(ctx, pgdb.Wrap(tx))
		check(t, n, err)
		got, err := record.Pluck(ctx, pgdb.Wrap(tx), title.SelectFrom(all.Order(id.Asc())))
		if err != nil || !slices.Equal(got, associationWriteSurvivors) {
			t.Fatal(got, err)
		}
	})
}

func TestRailsAssociationWrites(t *testing.T) {
	_, result := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+associationWriteSetup+`")
class Folder < ActiveRecord::Base
  has_many :notes, -> { where(visible: true) }
end
class Note < ActiveRecord::Base; end
notes = Folder.find(1).notes
raise unless notes.where.not(id: 5).update_all(title: "edited") == 1
raise unless notes.where.not(id: 1).delete_all == 1
survivors = Note.order(:id).pluck(:title)
draft = Note.new(id: 6, folder_id: 2, visible: true)
notes << draft
raise "wrong owner" unless draft.reload.folder_id == 1
puts survivors.to_json
`)
	var got []string
	if err := json.Unmarshal(result, &got); err != nil || !slices.Equal(got, associationWriteSurvivors) {
		t.Fatal(string(result), err)
	}
}
