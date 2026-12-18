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
	Dir, ImportPath                          string
	Imports, Deps, TestGoFiles, XTestGoFiles []string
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
	checkCampfireCutover(t, req)

	list := exec.CommandContext(t.Context(), "go", "list", "-json=Dir,ImportPath,Imports,Deps,TestGoFiles,XTestGoFiles", "./...")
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
		if pkg.ImportPath == "github.com/mbriggs/grail/mailer" {
			checkMailImports(t, pkg.Deps)
		}
		files := append(pkg.TestGoFiles, pkg.XTestGoFiles...)
		if len(files) > 0 && !covered[pkg.ImportPath] {
			t.Errorf("%s has tests but no required regression", pkg.ImportPath)
		}
		for _, file := range files {
			checkHistories(t, req, pkg.ImportPath, filepath.Join(pkg.Dir, file))
		}
	}
}

// Keep the cutover list tied to the required suites. Only a behavioral
// review can decide whether the paired tests exercise the same guarantees.
func checkCampfireCutover(t *testing.T, req requirements) {
	t.Helper()
	data, err := os.ReadFile("testdata/campfire.txt")
	if err != nil {
		t.Fatal(err)
	}
	required := make(map[string]bool)
	for key := range req.required {
		name := strings.TrimPrefix(key.Package, "github.com/mbriggs/grail/") + "." + key.Test
		required[name] = true
	}
	original := func(name string) bool {
		return strings.HasPrefix(name, "internal/campfirepg.") || strings.HasPrefix(name, "internal/campfirepg/")
	}
	seen := make(map[string]bool)
	for i, line := range strings.Split(string(data), "\n") {
		names := strings.Fields(line)
		if len(names) == 0 || names[0] == "#" {
			continue
		}
		if len(names) < 2 || seen[names[0]] {
			t.Errorf("campfire.txt line %d needs a unique source and at least one comparison", i+1)
		}
		seen[names[0]] = true
		for j, name := range names {
			if !required[name] || original(name) != (j == 0) {
				t.Errorf("campfire.txt line %d has an unexpected or non-required test %q", i+1, name)
			}
		}
	}
	for name := range required {
		if original(name) && !seen[name] {
			t.Errorf("campfire.txt omits %s", name)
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
	const fixture = "github.com/mbriggs/grail/internal/campfirepg/"
	inFixture := strings.HasPrefix(pkg.ImportPath+"/", fixture)
	if !inFixture && !strings.HasPrefix(pkg.ImportPath, "github.com/mbriggs/grail/examples/") {
		return
	}
	for _, dep := range pkg.Imports {
		if !strings.HasPrefix(dep, "github.com/mbriggs/grail/internal/") || (inFixture && strings.HasPrefix(dep, fixture)) {
			continue
		}
		t.Errorf("%s imports %s directly, which external applications cannot use", pkg.ImportPath, dep)
	}
}

// MIME, SMTP and file delivery must work without either database adapter.
func checkMailImports(t *testing.T, deps []string) {
	t.Helper()
	if len(deps) == 0 {
		t.Fatal("go list omitted mailer dependencies")
	}
	for _, dep := range deps {
		switch dep {
		case "github.com/jackc/pgx/v5", "modernc.org/sqlite", "github.com/mbriggs/grail/record", "github.com/mbriggs/grail/record/sqlite":
			t.Errorf("mailer pulls in %s", dep)
		}
	}
}
