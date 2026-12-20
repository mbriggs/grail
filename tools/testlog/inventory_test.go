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
	Dir, ImportPath                                   string
	Imports, Deps, GoFiles, TestGoFiles, XTestGoFiles []string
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
	required := make(map[string]bool)
	for key := range req.required {
		// bin/verify external excludes these prefixes without Playwright.
		if browserTest(key.Test) {
			t.Errorf("%s is required but excluded from standalone verification", localName(key))
		}
		covered[key.Package] = true
		required[localName(key)] = true
	}
	checkCampfireCutover(t, "campfire.txt", 68, required)
	references := make(map[string]bool)

	list := exec.CommandContext(t.Context(), "go", "list", "-json=Dir,ImportPath,Imports,Deps,TestGoFiles,XTestGoFiles", "github.com/mbriggs/grail/...")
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
		if len(files) == 0 {
			t.Errorf("%s needs a direct test file", pkg.ImportPath)
		}
		if !covered[pkg.ImportPath] {
			t.Errorf("%s has tests but no required regression", pkg.ImportPath)
		}
		for _, file := range files {
			checkHistories(t, req, pkg.ImportPath, filepath.Join(pkg.Dir, file), references)
		}
	}
	checkCampfireCutover(t, "campfire-reference.txt", 137, references)
}

func localName(key testKey) string {
	return strings.TrimPrefix(key.Package, "github.com/mbriggs/grail/") + "." + key.Test
}

func campfireFixture(name string) bool {
	return strings.HasPrefix(name, "internal/campfirepg.") || strings.HasPrefix(name, "internal/campfirepg/")
}

// Preserve the reviewed comparisons from the PostgreSQL prototype at
// 516acf76. Only the first column names a historical test.
func checkCampfireCutover(t *testing.T, file string, cases int, tests map[string]bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for i, line := range strings.Split(string(data), "\n") {
		names := strings.Fields(line)
		if len(names) == 0 || names[0] == "#" {
			continue
		}
		if len(names) < 2 || seen[names[0]] {
			t.Errorf("%s line %d needs a unique source and at least one comparison", file, i+1)
		}
		seen[names[0]] = true
		if !campfireFixture(names[0]) {
			t.Errorf("%s line %d needs a historical case", file, i+1)
		}
		for _, name := range names[1:] {
			if !tests[name] || campfireFixture(name) {
				t.Errorf("%s line %d has an unexpected test %q", file, i+1, name)
			}
		}
	}
	if len(seen) != cases {
		t.Errorf("%s covers %d historical cases, want %d", file, len(seen), cases)
	}
}

func checkHistories(t *testing.T, req requirements, pkg, path string, references map[string]bool) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !strings.HasPrefix(fn.Name.Name, "Test") {
			continue
		}
		key := testKey{pkg, fn.Name.Name}
		if fn.Recv == nil && key.Test != "TestMain" {
			references[localName(key)] = true
		}
		if req.required[key] {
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
	if !strings.HasPrefix(pkg.ImportPath, "github.com/mbriggs/grail/examples/") {
		return
	}
	for _, dep := range pkg.Imports {
		if !strings.HasPrefix(dep, "github.com/mbriggs/grail/internal/") {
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
