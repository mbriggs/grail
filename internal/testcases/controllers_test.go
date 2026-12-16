package testcases

import (
	"go/parser"
	"testing"
)

func TestDirectSQL(t *testing.T) {
	for source, want := range map[string]bool{
		"db.QueryRowContext(ctx, query, id)": true,
		"tx.Exec(ctx, command)":              true,
		"arel.Raw[*User,string](parts)":      true,
		"`SELECT name FROM rooms`":           true,
		"`delete from memberships`":          true,
		"r.URL.Query()":                      false,
		"members.Query()":                    false,
		"tokenizer.Raw()":                    false,
		"`DELETE /users/me/avatar`":          false,
		"`Create product`":                   false,
	} {
		expr, err := parser.ParseExpr(source)
		if err != nil {
			t.Fatal(err)
		}
		if directSQL(expr) != want {
			t.Errorf("directSQL(%s) should be %t", source, want)
		}
	}
}
