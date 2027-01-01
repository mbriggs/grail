package lint

import (
	"fmt"
	"go/ast"
	"go/parser"
	"testing"
)

func TestOnlyColumn(t *testing.T) {
	t.Parallel()
	for target, want := range map[string]bool{
		`(slug COLLATE pg_catalog."default")`: true,
		`("slug" COLLATE "BINARY")`:           true,
		`(slug)`:                              true,
		`(slug pg_catalog.int8_ops)`:          true,
		``:                                    true,
		`(lower(slug) COLLATE pg_catalog."default")`:    false,
		`((slug || name) COLLATE pg_catalog."default")`: false,
		`(slugs)`: false,
		`(slug COLLATE pg_catalog."default") WHERE (deleted IS NULL)`: false,
		`("slug" COLLATE "BINARY") WHERE deleted IS NULL`:             false,
	} {
		expr, err := parser.ParseExpr(fmt.Sprintf(`record.UniqueIndex{Name: "x", Columns: []string{"slug"}, TargetSQL: %q}`, target))
		if err != nil {
			t.Fatal(err)
		}
		if got := onlyColumn(expr.(*ast.CompositeLit), "slug"); got != want {
			t.Errorf("%s: %v", target, got)
		}
	}
	pair, err := parser.ParseExpr(`record.UniqueIndex{Columns: []string{"slug", "name"}}`)
	if err != nil || onlyColumn(pair.(*ast.CompositeLit), "slug") {
		t.Error("a pair of columns is as good as one", err)
	}
}
