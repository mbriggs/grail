package main

import (
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/migrate"
)

func TestMigrateOneDirection(t *testing.T) {
	t.Parallel()
	files := fstest.MapFS{
		"1_first.sql":  {Data: []byte("CREATE TABLE first(id INTEGER);\n---- create above / drop below ----\nDROP TABLE first;")},
		"2_second.sql": {Data: []byte("CREATE TABLE second(id INTEGER);\n---- create above / drop below ----\nDROP TABLE second;")},
	}
	o := dbOptions{op: "db:migrate:up", r: migrate.Runner{Environment: "test", SQLitePath: filepath.Join(t.TempDir(), "db.sqlite"), Sources: []fs.FS{files}}}
	if err := o.migrate(t.Context()); err == nil {
		t.Fatal("accepted zero version")
	}
	o.target = 2
	for _, op := range []string{"db:migrate:up", "db:migrate:down"} {
		o.op = op
		if err := o.migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		statuses, err := o.r.Status(t.Context())
		if err != nil || len(statuses) != 2 || statuses[0].Applied || statuses[1].Applied != (op == "db:migrate:up") {
			t.Fatal(op, statuses, err)
		}
	}
}
