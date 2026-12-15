package arel_test

import (
	"database/sql"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
)

var escapeCases = []string{"", "tea", `a_b%`, `a\b`, `"Tea's_%"\`, "茶_%", "a\nb"}

func TestPostgresLikeLiteral(t *testing.T) {
	db := stdlib.OpenDBFromPool(testdb.Postgres(t))
	defer db.Close()
	for _, value := range escapeCases {
		checkLikeLiteral(t, db, arel.PostgreSQL, value)
	}
}

func FuzzSQLiteLikeLiteral(f *testing.F) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		f.Fatal(err)
	}
	defer db.Close()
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
	defer tx.Rollback()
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
	defer rows.Close()
	var got string
	if !rows.Next() {
		t.Fatalf("missing match for %q: %v", value, rows.Err())
	}
	if err = rows.Scan(&got); err != nil || got != value || rows.Next() || rows.Err() != nil {
		t.Fatalf("%q: got %q scan=%v rows=%v", value, got, err, rows.Err())
	}
}
