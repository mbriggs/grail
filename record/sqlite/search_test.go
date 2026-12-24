package sqlite_test

import (
	"testing"

	"github.com/mbriggs/grail/arel"
)

func TestContainsFold(t *testing.T) {
	db := open(t)
	_, err := db.ExecContext(t.Context(), `CREATE TABLE entries(name TEXT NOT NULL);
INSERT INTO entries VALUES ('50% OFF'), ('500 off'), ('a_b'), ('axb'), ('c\d')`)
	must(t, err)
	name := arel.BindSQLiteText[any]("name")
	for search, want := range map[string]string{"0% o": "50% OFF", "A_B": "a_b", `C\`: `c\d`, "off": "50% OFF|500 off"} {
		text, args, err := name.SelectFrom(arel.From[any]("", "entries").Where(name.ContainsFold(search)).Order(name.Asc())).BuildFor(arel.SQLite)
		must(t, err)
		var got string
		must(t, db.QueryRowContext(t.Context(), "SELECT group_concat(name, '|') FROM ("+text+")", args...).Scan(&got))
		if got != want {
			t.Errorf("%q found %q, want %q", search, got, want)
		}
	}
}
