package testdb

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
)

type ended struct {
	testing.TB
	why string
}

func (e *ended) Fatalf(format string, args ...any) { e.why = fmt.Sprintf(format, args...) }

func TestRunAndRead(t *testing.T) {
	db := sqlite.Wrap(SQLite(t))
	Run(t, db, "CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT); INSERT INTO items(name) VALUES ('Tea'), (NULL)")
	Run(t, db, "UPDATE items SET name=? WHERE id=?", "Mug", 1)
	if n, name := Read[int64](t, db, "SELECT count(*) FROM items"), Read[string](t, db, "SELECT name FROM items WHERE id=?", 1); n != 2 || name != "Mug" {
		t.Fatal(n, name)
	}
	if name := Read[*string](t, db, "SELECT name FROM items WHERE id=2"); name != nil {
		t.Fatal(*name)
	}
	for _, sql := range []string{"SELECT name FROM items WHERE id=9", "SELECT nope FROM items"} {
		fake := &ended{TB: t}
		if Read[string](fake, db, sql); !strings.HasPrefix(fake.why, sql+": ") {
			t.Error("missing reason", fake.why)
		}
	}
	fake := &ended{TB: t}
	if Run(fake, db, "DROP TABLE nope"); !strings.Contains(fake.why, "nope") {
		t.Error(fake.why)
	}
}
