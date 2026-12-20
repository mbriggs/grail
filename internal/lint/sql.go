// Package lint checks Grail application conventions.
package lint

import (
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

func matchesRole(path, pkg string, role func(string) bool) bool {
	path = strings.ReplaceAll(path, `\`, "/")
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(path)), "/") {
		if role(part) {
			return true
		}
	}
	name := strings.TrimSuffix(filepath.Base(path), ".go")
	suffix := name[strings.LastIndexByte(name, '_')+1:]
	return role(pkg) || role(suffix)
}

func webRole(name string) bool {
	switch name {
	case "web", "controller", "controllers",
		"filter", "filters", "channel", "channels", "handler", "handlers", "middleware":
		return true
	}
	return viewRole(name)
}

func viewRole(name string) bool {
	switch name {
	case "view", "views", "template", "templates", "helper", "helpers", "viewhelper", "viewhelpers", "view_helper", "view_helpers":
		return true
	}
	return false
}

// Require SQL structure so labels like "Select a user" stay valid.
var statement = regexp.MustCompile(`(?is)^\s*(?:` +
	`select\s+(?:distinct\s+)?(?:\*|\d+\b|\w+\s*\(|\S+\s*,|\S+\s+(?:as\s+\S+\s+)?from\b)|` +
	`insert\s+into\b|update\s+\S+\s+set\b|delete\s+from\b|with\s+\w+\s+as\s*\(|` +
	`(?:create|alter|drop)\s+(?:table|index|view|schema)\b|truncate\s+table\b)`)

// Both record adapters accept typed Arel statements.
func recordImports(root ast.Node) map[string]bool {
	names := map[string]bool{}
	if file, ok := root.(*ast.File); ok {
		for _, imp := range file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if recordPackage(p) {
				name := filepath.Base(p)
				if imp.Name != nil {
					name = imp.Name.Name
				}
				names[name] = true
			}
		}
	}
	return names
}

// CheckSQL visits Go syntax shared by source files and template expressions.
func CheckSQL(root ast.Node, report func(token.Pos, string)) {
	checkSQL(root, nil, report)
}

func checkSQL(root ast.Node, info *types.Info, report func(token.Pos, string)) {
	records := recordImports(root)
	ast.Inspect(root, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.BasicLit:
			if n.Kind == token.STRING {
				value, err := strconv.Unquote(n.Value)
				if err == nil && statement.MatchString(value) {
					report(n.Pos(), "SQL text belongs in the domain layer")
				}
			}
		case *ast.CallExpr:
			return checkSQLCall(n, records, info, report)
		}
		return true
	})
}

func checkSQLCall(n *ast.CallExpr, records map[string]bool, info *types.Info, report func(token.Pos, string)) bool {
	sel := selector(n.Fun)
	if sel == nil || len(n.Args) == 0 {
		return true
	}
	if id, ok := sel.X.(*ast.Ident); ok && records[id.Name] && sel.Sel.Name == "Exec" && (info == nil || info.Selections[sel] == nil) {
		return true
	}
	switch sel.Sel.Name {
	case "Query", "QueryContext", "QueryRow", "QueryRowContext", "Exec", "ExecContext",
		"Raw", "OnConflictSQL", "Prepare", "PrepareContext", "SendBatch", "CopyFrom":
		if info != nil && info.ObjectOf(sel.Sel) != nil && !driverCall(info, sel) && owner(info, sel.Sel) != "github.com/mbriggs/grail/arel" {
			return true
		}
		report(sel.Sel.Pos(), "SQL call "+sel.Sel.Name+" belongs in the domain layer")
		return false
	}
	return true
}
