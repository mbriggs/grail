package arel_test

import (
	"database/sql"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

func priorityUpdate(t *testing.T, q arel.Select[item], d arel.Dialect) (string, []any) {
	t.Helper()
	q = q.InOrderOf(arel.Values(group, 10).ThenNull()).GroupBy(id)
	target, err := sqlcore.GroupedWriteScope(q, []string{"id"}, nil)
	must(t, err)
	update, err := sqlcore.FilteredUpdate(target, score.Set(42))
	must(t, err)
	stmt, args, err := update.BuildFor(d)
	must(t, err)
	return stmt, args
}

func TestPriorityWrite(t *testing.T) {
	t.Run("joined priority", func(t *testing.T) {
		db, _, q := fixture(t)
		// Only the inner query can see the joined alias.
		joined := q.Join(arel.JoinOn[item](q.As("other")))
		otherTeam := arel.Ref[item]("other", group)
		priority := arel.Values(otherTeam, 10)
		target, err := sqlcore.GroupedWriteScope(joined.InOrderOf(priority).GroupBy(id, otherTeam), []string{"id"}, nil)
		must(t, err)
		ids(t, db, target, 1, 2, 3)
	})
	t.Run("postgres", func(t *testing.T) {
		ctx := t.Context()
		db, _, q := fixture(t)
		stmt, args := priorityUpdate(t, q, arel.PostgreSQL)
		other, err := pgx.ConnectConfig(ctx, db.Config())
		must(t, err)
		defer testcases.CloseContext(t, other)
		tx, err := db.Begin(ctx)
		must(t, err)
		defer testdb.Rollback(t, tx)
		_, err = tx.Exec(ctx, "UPDATE items SET team=20 WHERE id=1")
		must(t, err)
		done := make(chan error, 1)
		go func() {
			_, err := other.Exec(ctx, stmt, args...)
			done <- err
		}()
		testdb.WaitForBlock(t, ctx, tx, other.PgConn().PID(), done)
		must(t, tx.Commit(ctx))
		must(t, <-done)
		ids(t, db, q.Where(score.Eq(42)), 2)
	})
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		must(t, err)
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		_, err = db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY, team INTEGER, score INTEGER); INSERT INTO items VALUES(1,20,3),(2,10,7),(3,NULL,2)")
		must(t, err)
		stmt, args := priorityUpdate(t, arel.From[item]("", "items"), arel.SQLite)
		_, err = db.ExecContext(t.Context(), stmt, args...)
		must(t, err)
		var got string
		must(t, db.QueryRowContext(t.Context(), "SELECT group_concat(id ORDER BY id) FROM items WHERE score=42").Scan(&got))
		if got != "2,3" {
			t.Fatal(got)
		}
	})
}
