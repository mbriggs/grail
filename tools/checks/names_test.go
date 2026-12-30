package checks

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A comparison lists the live tools that a test asks for and the helpers it calls.
type comparison struct {
	uses  []string
	calls []string
}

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
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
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
	for key := range functions {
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
		if len(uses) > 0 {
			slices.Sort(uses)
			tests[key] = comparison{uses: slices.Compact(uses)}
		}
	}
	return tests, nil
}

func inspectReferences(fn *ast.FuncDecl, pkg string) comparison {
	var c comparison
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

// The name of a test decides whether it may skip before a commit and which part of the slow
// run has it. A recorded Rails result also needs the live test that made it.
func checkLiveTests(t *testing.T, recorded map[string]bool) {
	t.Helper()
	entries, err := discover(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	for key, entry := range entries {
		_, name, _ := strings.Cut(key, ".")
		browser := strings.HasPrefix(name, "TestBrowser")
		if !browser && !strings.HasPrefix(name, "TestRails") && !strings.HasPrefix(name, "TestSolid") {
			t.Errorf("%s uses %v, so its name must start with TestRails, TestSolid or TestBrowser", key, entry.uses)
		}
		if browser != slices.Contains(entry.uses, "GRAIL_PLAYWRIGHT") {
			t.Errorf("%s uses %v: a TestBrowser opens a browser, and no other test does", key, entry.uses)
		}
	}
	for name := range recorded {
		if !slices.Contains(entries[name].uses, "GRAIL_RAILS_ROOT") {
			t.Errorf("%s has a recorded result, but no test compares it with Rails", name)
		}
	}
}

func checkExampleImports(t *testing.T, pkg listedPackage) {
	t.Helper()
	if !strings.HasPrefix(pkg.ImportPath, modulePrefix+"examples/") {
		return
	}
	for _, dep := range pkg.Imports {
		if !strings.HasPrefix(dep, modulePrefix+"internal/") {
			continue
		}
		t.Errorf("%s imports %s directly, which external applications cannot use", pkg.ImportPath, dep)
	}
}
