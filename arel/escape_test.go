package arel_test

import (
	"database/sql"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

var escapeCases = []string{"", "tea", `a_b%`, `a\b`, `"Tea's_%"\`, "茶_%", "a\nb"}

func TestPostgresLikeLiteral(t *testing.T) {
	db := stdlib.OpenDBFromPool(testdb.Postgres(t))
	defer testcases.Close(t, db)
	for _, value := range escapeCases {
		checkLikeLiteral(t, db, arel.PostgreSQL, value)
	}
}

func FuzzSQLiteLikeLiteral(f *testing.F) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		f.Fatal(err)
	}
	defer testcases.Close(f, db)
	for _, value := range escapeCases {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if len(value) > 60 || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return
		}
		checkLikeLiteral(t, db, arel.SQLite, value)
	})
}

// The second row would also match if wildcards were interpreted as operators.
func checkLikeLiteral(t *testing.T, db *sql.DB, d arel.Dialect, value string) {
	t.Helper()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	if _, err = tx.ExecContext(ctx, "CREATE TEMP TABLE items(title TEXT)"); err != nil {
		t.Fatal(err)
	}
	other := strings.NewReplacer("_", "!", "%", "!").Replace(value)
	if other == value {
		other += "!"
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO items VALUES ($1),($2)", value, other); err != nil {
		t.Fatal(err)
	}
	q := arel.From[item]("", "items").As("t" + value).Where(title.Like(arel.EscapeLike(value)))
	query, args, err := q.BuildFor(d)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	var got string
	if !rows.Next() {
		t.Fatalf("missing match for %q: %v", value, rows.Err())
	}
	if err = rows.Scan(&got); err != nil || got != value || rows.Next() || rows.Err() != nil {
		t.Fatalf("%q: got %q scan=%v rows=%v", value, got, err, rows.Err())
	}
}

func TestForeignKeyAffinity(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	must(t, err)
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(t.Context(), "CREATE TABLE pairs(parent TEXT,child INTEGER); INSERT INTO pairs VALUES('01',1),('1',1)")
	must(t, err)
	pred := sqlcore.ForeignKeyJoinEqual[item]("pairs", "parent", "pairs", "child")
	query, args, err := arel.From[item]("", "pairs").Where(pred).BuildCountFor(arel.SQLite)
	must(t, err)
	var n int
	must(t, db.QueryRowContext(t.Context(), query, args...).Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
}
