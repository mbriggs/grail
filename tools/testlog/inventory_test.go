package main

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type listedPackage struct {
	Dir, ImportPath                    string
	Imports, TestGoFiles, XTestGoFiles []string
}

// Check the independent inventory against packages included by Go. In
// particular, adding a finite model must make it into whole-suite replays.
func TestVerificationInventory(t *testing.T) {
	data, err := os.ReadFile("required.txt")
	if err != nil {
		t.Fatal(err)
	}
	req, err := parseRequirements(string(data), 1)
	if err != nil {
		t.Fatal(err)
	}
	covered := make(map[string]bool)
	for key := range req.required {
		covered[key.Package] = true
	}

	list := exec.CommandContext(t.Context(), "go", "list", "-json=Dir,ImportPath,Imports,TestGoFiles,XTestGoFiles", "./...")
	list.Dir = "../.."
	list.Stderr = os.Stderr
	out, err := list.Output()
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var pkg listedPackage
		if err := dec.Decode(&pkg); err != nil {
			t.Fatal(err)
		}
		checkExampleImports(t, pkg)
		files := append(pkg.TestGoFiles, pkg.XTestGoFiles...)
		if len(files) > 0 && !covered[pkg.ImportPath] {
			t.Errorf("%s has tests but no required regression", pkg.ImportPath)
		}
		for _, file := range files {
			checkHistories(t, req, pkg.ImportPath, filepath.Join(pkg.Dir, file))
		}
	}
}

func checkHistories(t *testing.T, req requirements, pkg, path string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !strings.HasPrefix(fn.Name.Name, "Test") || req.required[testKey{pkg, fn.Name.Name}] {
			continue
		}
		for node := range ast.Preorder(fn) {
			if sel, ok := node.(*ast.SelectorExpr); ok && sel.Sel.Name == "Expect" {
				if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == "testcases" {
					t.Errorf("%s.%s uses testcases.Expect but is missing from required.txt", pkg, fn.Name.Name)
					break
				}
			}
		}
	}
}

func checkExampleImports(t *testing.T, pkg listedPackage) {
	t.Helper()
	if !strings.HasPrefix(pkg.ImportPath, "grail/examples/") {
		return
	}
	for _, dep := range pkg.Imports {
		if !strings.HasPrefix(dep, "grail/internal/") {
			continue
		}
		// Remove each remaining adapter exception when its app switches.
		if (pkg.ImportPath == "grail/examples/campfire/web" || pkg.ImportPath == "grail/examples/store/web") &&
			(dep == "grail/internal/view" || dep == "grail/internal/dispatch") {
			continue
		}
		t.Errorf("%s imports %s directly, which external applications cannot use", pkg.ImportPath, dep)
	}
}
