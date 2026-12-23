package testlog

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

type comparison struct {
	uses  []string
	calls []string
	cross bool
}

// Read once per verification process. The same checker runs from the
// workspace root and in package tests under tools/.
var inventory = sync.OnceValues(func() (map[string]comparison, error) {
	root, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	for {
		if _, err = os.Stat(filepath.Join(root, "go.work")); err == nil {
			break
		}
		if filepath.Dir(root) == root {
			return nil, fmt.Errorf("cannot find Grail workspace: %w", err)
		}
		root = filepath.Dir(root)
	}
	return discover(os.DirFS(root))
})

func discover(tree fs.FS) (map[string]comparison, error) {
	functions := map[string]comparison{}
	err := fs.WalkDir(tree, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || d.Name() == "testdata" || d.Name() == "node_modules") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := fs.ReadFile(tree, path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			return err
		}
		indexFunctions(functions, file, filepath.ToSlash(filepath.Dir(path))+".")
		return nil
	})
	if err != nil {
		return nil, err
	}
	tests := map[string]comparison{}
	for key, f := range functions {
		if !strings.HasPrefix(key[strings.LastIndexByte(key, '.')+1:], "Test") {
			continue
		}
		seen := map[string]bool{}
		var uses []string
		var visit func(string)
		visit = func(name string) {
			if seen[name] {
				return
			}
			seen[name] = true
			current := functions[name]
			uses = append(uses, current.uses...)
			for _, call := range current.calls {
				visit(call)
			}
		}
		visit(key)
		if len(uses) > 0 || f.cross {
			slices.Sort(uses)
			tests[key] = comparison{uses: slices.Compact(uses), cross: f.cross}
		}
	}
	return tests, nil
}

func inspectReferences(fn *ast.FuncDecl, pkg string) comparison {
	c := comparison{cross: strings.Contains(fn.Doc.Text(), "grail:cross")}
	for node := range ast.Preorder(fn.Body) {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			continue
		}
		if name, direct := call.Fun.(*ast.Ident); direct {
			c.calls = append(c.calls, pkg+name.Name)
			continue
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		x, ok := sel.X.(*ast.Ident)
		if ok && x.Name == "browsertest" && sel.Sel.Name == "Run" {
			c.uses = append(c.uses, "GRAIL_PLAYWRIGHT")
		}
		if !ok || x.Name != "testcases" {
			continue
		}
		switch sel.Sel.Name {
		case "RailsFixture":
			c.uses = append(c.uses, "GRAIL_RAILS_ROOT")
		case "Reference":
			if len(call.Args) == 2 {
				if arg, ok := call.Args[1].(*ast.BasicLit); ok {
					value, _ := strconv.Unquote(arg.Value)
					c.uses = append(c.uses, value)
				}
			}
		}
	}
	return c
}

func indexFunctions(functions map[string]comparison, file *ast.File, pkg string) {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil {
			continue
		}
		functions[pkg+fn.Name.Name] = inspectReferences(fn, pkg)
	}
}
