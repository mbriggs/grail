package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
)

func TestSQLiteAddReference(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"author:references", "author:belongs_to"} {
		t.Run(field, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "books.db")
			app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": path, "GRAIL_ENV": "development"}}
			run := func(args ...string) {
				t.Helper()
				if err := app.run(ctx, args); err != nil {
					t.Fatal(args, err)
				}
			}
			run("g", "model", "Author")
			run("g", "model", "Book")
			run("db:migrate")
			db, err := sqlitefile.Open(path, false)
			if err != nil {
				t.Fatal(err)
			}
			defer testcases.Close(t, db)
			db.SetMaxOpenConns(1)
			exec := func(query string) {
				t.Helper()
				if _, err := db.ExecContext(ctx, query); err != nil {
					t.Fatal(query, err)
				}
			}
			count := func(query string, want int) {
				t.Helper()
				var got int
				if err := db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
					t.Fatalf("%s: got %d, want %d: %v", query, got, want, err)
				}
			}
			exec("PRAGMA foreign_keys=ON")
			run("g", "migration", "AddAuthorToBooks", field)
			run("db:migrate")
			const column = "SELECT count(*) FROM pragma_table_info('books') WHERE name='author_id' AND \"notnull\""
			const index = "SELECT count(*) FROM pragma_index_list('books') WHERE name='index_books_on_author_id'"
			count(column, 1)
			count(index, 1)
			const insert = "INSERT INTO books(created_at,updated_at,author_id) VALUES(CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,1)"
			if _, err := db.ExecContext(ctx, insert); err == nil {
				t.Fatal("accepted missing parent")
			}
			exec("INSERT INTO authors(id,created_at,updated_at) VALUES(1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)")
			exec(insert)
			run("db:rollback")
			count(index, 0)
			if err := app.run(ctx, []string{"db:migrate"}); err == nil || !strings.Contains(err.Error(), "NOT NULL") {
				t.Fatalf("expected missing backfill error, got %v", err)
			}
			count("SELECT count(*) FROM books WHERE id=1", 1)
			count("SELECT count(*) FROM pragma_table_info('books') WHERE name='author_id'", 0)
			count(index, 0)
			if err := app.run(ctx, []string{"db:check"}); !errors.Is(err, migrate.ErrPending) {
				t.Fatalf("expected pending reference: %v", err)
			}
			exec("DELETE FROM books")
			run("db:migrate")
			count(column, 1)
			count(index, 1)
			run("db:check")
		})
	}
}
