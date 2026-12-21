package pg_test

import (
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/schema/pg"
	"testing"
)

func TestExpressionCollationMetadata(t *testing.T) {
	db := testdb.Postgres(t)
	ctx := t.Context()
	_, err := db.Exec(ctx, `CREATE TABLE expression_collation (value text);
 CREATE UNIQUE INDEX expression_c ON expression_collation ((lower(value) COLLATE "C"));`)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tables, err := pg.Inspect(ctx, conn.Conn(), "public")
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if table.Name == "expression_collation" {
			idx := table.Indexes[0]
			if !idx.NonstandardOrder || idx.NonstandardEquality {
				t.Fatalf("deterministic expression collation: %+v", idx)
			}
			return
		}
	}
	t.Fatal("missing table")
}
