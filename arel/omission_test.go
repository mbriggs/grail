package arel_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestMissingTable(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	must(t, err)
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(t.Context(), `CREATE TABLE "" (id INTEGER PRIMARY KEY); INSERT INTO "" VALUES (42)`)
	must(t, err)
	var missing arel.Select[post]
	for name, q := range map[string]arel.Select[post]{
		"explicit": arel.From[post]("", ""),
		"zero":     missing,
		"derived":  arel.Derived(missing, "posts"),
		"join":     arel.From[post]("", "").As("p").Join(arel.JoinOn[post](missing.As("other"))),
	} {
		stmt, args, err := q.BuildFor(arel.SQLite)
		if name != "explicit" && err != nil && stmt == "" && args == nil {
			continue
		}
		must(t, err)
		var id int
		must(t, db.QueryRowContext(t.Context(), stmt, args...).Scan(&id))
		if name != "explicit" || id != 42 {
			t.Errorf("%s read row %d with %s", name, id, stmt)
		}
	}
}

func TestDiscardedOrder(t *testing.T) {
	base := arel.From[post]("", "posts")
	key := []arel.Expr[post, any]{arel.Column[post, any]("id").Expr()}
	for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		for name, order := range map[string]arel.Order[post]{
			"missing": {},
			"range":   arel.Range[post, int32, int32]{Column: "span", Subtype: "int4"}.Lower().Asc(),
			"valid":   arel.Bind[post](1).Desc(),
		} {
			q := base.Order(order)
			check := func(path string) func(string, []any, error) {
				return func(stmt string, args []any, err error) {
					invalid := name == "missing" || name == "range" && d == arel.SQLite
					if invalid && (err == nil || stmt != "" || args != nil) ||
						!invalid && (err != nil || strings.Contains(stmt, "ORDER BY") || len(args) != 0) {
						t.Errorf("dialect %v %s %s: %s %v %v", d, name, path, stmt, args, err)
					}
				}
			}
			check("count")(q.BuildCountFor(d))
			check("exists")(base.Where(arel.Exists[post](q)).BuildFor(d))
			check("aggregate")(arel.CountOf(q, arel.Column[post, int64]("id")).BuildFor(d))
			check("membership")(base.Where(sqlcore.InKeyQuery(key, q)).BuildFor(d))
		}
	}
}
