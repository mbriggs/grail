package testcases

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/lint"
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
		found := false
		lint.CheckSQL(expr, func(token.Pos, string) { found = true })
		if found != want {
			t.Errorf("directSQL(%s) should be %t", source, want)
		}
	}
}

func TestHandlerBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mixed.go")
	if err := os.WriteFile(path, []byte(`package mixed
func store(){db.Exec(ctx,stmt)}
func show(w http.ResponseWriter){db.Query[int](ctx,stmt)}
`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := controllerProblems(t, path); len(got) != 1 || !strings.Contains(got[0], "SQL call Query") {
		t.Fatal(got)
	}
}
