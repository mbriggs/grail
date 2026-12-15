package record_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"grail/arel"
	"grail/internal/testdb"
	"grail/record"
)

func TestDeleteLinksCardinality(t *testing.T) {
	ctx := t.Context()
	tx, err := testdb.Postgres(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `CREATE TEMP TABLE people(id bigint PRIMARY KEY);
		INSERT INTO people VALUES (1),(2),(3);
		CREATE TEMP TABLE follows(follower bigint REFERENCES people, followed bigint REFERENCES people);
		INSERT INTO follows VALUES (1,2),(1,3),(1,3),(2,1),(3,2)`)
	if err != nil {
		t.Fatal(err)
	}

	type person struct{ ID int64 }
	type follow struct{ Follower, Followed int64 }
	key := func(p *person) []arel.Argument {
		return []arel.Argument{arel.Arg("pg_catalog", "int8", p.ID)}
	}
	id := []string{"id"}
	base := record.NewAssociation("Following", record.From[person]("", "people"), []string{"follower"}, key, nil).WithParent("people", id)
	path := record.NewThrough(base, record.From[follow]("", "follows"), "edge", id, []string{"followed"}, id).WithSource("people", false)
	links := record.NewLinks(path, record.NewStore[follow]("", "follows", nil, nil, nil), key)
	for _, want := range []int64{1, 0} {
		if n, err := links.DeleteLinks(ctx, tx, person{1}, person{2}); err != nil || n != want {
			t.Fatalf("delete 1→2 got %d, %v, want %d", n, err, want)
		}
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n, err := links.DeleteLinks(ctx, sp, person{1}, person{3})
	var pg *pgconn.PgError
	if n != 0 || !errors.As(err, &pg) || pg.Code != "21000" {
		t.Fatalf("duplicate edge got %d, %v, want cardinality violation", n, err)
	}
	if err := sp.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var remaining string
	err = tx.QueryRow(ctx, `SELECT string_agg(follower || '>' || followed, ',' ORDER BY follower, followed) FROM follows`).Scan(&remaining)
	if err != nil || remaining != "1>3,1>3,2>1,3>2" {
		t.Fatal(remaining, err)
	}
}
