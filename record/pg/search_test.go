package pg_test

import (
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestContainsFold(t *testing.T) {
	ctx := t.Context()
	tx, err := testdb.Postgres(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.RollbackContext(ctx, t, tx)
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE entries(name TEXT NOT NULL);
INSERT INTO entries VALUES ('50% OFF'), ('500 off'), ('a_b'), ('axb'), ('c\d')`); err != nil {
		t.Fatal(err)
	}
	name := arel.BindText[any]("name")
	for search, want := range map[string][]string{"0% o": {"50% OFF"}, "A_B": {"a_b"}, `C\`: {`c\d`}, "0 OFF": {"500 off"}} {
		text, args, err := name.SelectFrom(arel.From[any]("", "entries").Where(name.ContainsFold(search))).BuildFor(arel.PostgreSQL)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := tx.Query(ctx, text, args...)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q found %q %v, want %q", search, got, err, want)
		}
	}
}
