package testcases

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Controllers may compose typed relations and own transactions. Keep SQL
// text and driver calls in domain code, including in direct HTTP handlers.
var sqlText = regexp.MustCompile(`(?is)^\s*(select\s+.+\s+from|insert\s+into|update\s+\S+\s+set|delete\s+from|with\s+\S+\s+as|(create|alter|drop)\s+(table|index|view))\b`)

func directSQL(n ast.Node) bool {
	switch x := n.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			s, _ := strconv.Unquote(x.Value)
			return sqlText.MatchString(s)
		}
	case *ast.CallExpr:
		fn := ast.Unparen(x.Fun)
		switch indexed := fn.(type) {
		case *ast.IndexExpr:
			fn = indexed.X
		case *ast.IndexListExpr:
			fn = indexed.X
		}
		if sel, ok := fn.(*ast.SelectorExpr); ok {
			switch sel.Sel.Name {
			case "Query", "QueryContext", "QueryRow", "QueryRowContext", "Exec", "ExecContext", "Prepare", "PrepareContext", "Raw", "OnConflictSQL", "SendBatch", "CopyFrom":
				return len(x.Args) > 0 // URL.Query(), Relation.Query() and Tokenizer.Raw() take no arguments.
			}
		}
	}
	return false
}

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

func checkControllerSQL(t *testing.T, path string) {
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	check := func(root ast.Node) {
		for n := range ast.Preorder(root) {
			if directSQL(n) {
				t.Errorf("%v: move controller SQL to the domain", set.Position(n.Pos()))
			}
		}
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
			checkControllerSQL(t, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
