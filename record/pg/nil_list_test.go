package pg_test

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// As NULL, a nil list makes <> ALL match nothing and hides every row.
func TestNilList(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	base := testdb.Postgres(t)
	type color string
	for name, mode := range map[string]pgx.QueryExecMode{"prepared": pgx.QueryExecModeCacheStatement, "exec": pgx.QueryExecModeExec, "simple": pgx.QueryExecModeSimpleProtocol} {
		config := base.Config()
		config.ConnConfig.DefaultQueryExecMode = mode
		pool, err := pgxpool.NewWithConfig(ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		db := pgdb.Wrap(pool)
		count := record.Query[int64]{Dialect: arel.PostgreSQL, SQL: "SELECT count(*) FROM generate_series(1,3) n WHERE n <> ALL($1::int[])", Dest: func(n *int64) []any { return []any{n} }}
		for _, test := range []struct {
			skip []int32
			want int64
		}{{nil, 3}, {[]int32{}, 3}, {[]int32{2}, 2}} {
			if got, err := count.One(ctx, db, test.skip); err != nil || got != test.want {
				t.Errorf("%s: %v skipped to %d, %v", name, test.skip, got, err)
			}
			if got, err := count.Many(ctx, db, test.skip); err != nil || len(got) != 1 || got[0] != test.want {
				t.Errorf("%s: %v listed %v, %v", name, test.skip, got, err)
			}
			rows, err := record.Command{Dialect: arel.PostgreSQL, SQL: "SELECT n FROM generate_series(1,3) n WHERE n <> ALL($1::int[])"}.ExecRows(ctx, db, test.skip)
			if err != nil || rows != test.want {
				t.Errorf("%s: %v ran over %d, %v", name, test.skip, rows, err)
			}
		}
		null := record.Query[bool]{Dialect: arel.PostgreSQL, Dest: func(b *bool) []any { return []any{b} }}
		args := []any{nil}
		if name == "prepared" {
			// The other modes can't send a list of a named type, even with values in it.
			null.SQL = "SELECT $1::text[] IS NULL"
			if got, err := null.One(ctx, db, []color(nil)); err != nil || got {
				t.Errorf("a nil list of a named type as NULL is %v, %v", got, err)
			}
		} else if _, err := pool.Exec(ctx, "SELECT $1::text[]", []color{"red"}); err == nil {
			t.Errorf("%s: sends a list of a named type now, so test a nil one too", name)
		}
		for _, test := range []struct {
			cast string
			arg  any
			want bool
		}{{"text[]", (*[]string)(nil), true}, {"text[]", []string(nil), false}, {"bytea", []byte(nil), true}, {"bytea[]", [][]byte(nil), false}} {
			null.SQL, args[0] = "SELECT $1::"+test.cast+" IS NULL", test.arg
			if got, err := null.One(ctx, db, args...); err != nil || got != test.want {
				t.Errorf("%s: %T as NULL is %v, %v", name, test.arg, got, err)
			}
		}
	}
}
