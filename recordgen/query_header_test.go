package recordgen

import (
	"strings"
	"testing"
)

func TestQueryHeader(t *testing.T) {
	t.Parallel()
	const sql = "SELECT count(*) AS n FROM items WHERE state = :state;"
	for name, test := range map[string]struct{ text, want string }{
		"a comment inside":     {"-- Counts one state.\n\n-- params: state string\n-- The type can't be read.\n-- result: n int64\n" + sql, "db record.DB, state string) (int64, error)"},
		"a comment on SQL":     {"-- params: state string\n-- result: n int64\n-- Uses the index.\n" + sql, `"-- Uses the index.\nSELECT count(*)`},
		"params after SQL":     {"-- result: n int64\n" + sql + "\n-- params: state string", `queries.sql:1: Count: "-- params: state string" has to come before the SQL`},
		"params in the middle": {"-- result: n int64\nSELECT count(*) AS n FROM items\n  -- params: state string\nWHERE state = :state;", "has to come before the SQL"},
	} {
		file := QueryFile{Text: "-- name: Count :one\n" + test.text, Describe: func(string) (Description, error) {
			return Description{Params: []SQLField{{Name: ":state"}}, Columns: []SQLField{{Name: "n"}}}, nil
		}}
		out, err := SQLite.Generate("items", nil, Options{Queries: file})
		if err != nil && !strings.Contains(err.Error(), test.want) || err == nil && !strings.Contains(strings.ReplaceAll(string(out), "ctx context.Context, ", ""), test.want) {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
}
