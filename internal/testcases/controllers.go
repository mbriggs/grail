package testcases

import (
	"fmt"
	"github.com/mbriggs/grail/internal/lint"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"

	"strings"
	"testing"
)

func httpHandler(fn *ast.FuncType) bool {
	for n := range ast.Preorder(fn) {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "http" && (sel.Sel.Name == "Request" || sel.Sel.Name == "ResponseWriter") {
				return true
			}
		}
	}
	return false
}

func controllerProblems(t *testing.T, path string) []string {
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var problems []string
	visitControllerSQL(f, func(pos token.Pos, msg string) {
		problems = append(problems, fmt.Sprintf("%v: %s", set.Position(pos), msg))
	})
	return problems
}

func visitControllerSQL(f *ast.File, report func(token.Pos, string)) {
	check := func(root ast.Node) {
		lint.CheckSQL(root, report)
	}
	if f.Name.Name == "web" {
		check(f)
		return
	}
	// SQLite inventory mixes handlers with storage and maintenance operations.
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncDecl:
			if httpHandler(x.Type) {
				check(n)
				return false
			}
		case *ast.FuncLit:
			if httpHandler(x.Type) {
				check(n)
				return false
			}
		}
		return true
	})
}

// CheckControllers checks application handlers, including generated shops.
func CheckControllers(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") && !strings.HasSuffix(path, ".gen.go") {
			for _, problem := range controllerProblems(t, path) {
				t.Error(problem)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
