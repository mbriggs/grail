package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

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
	declared := make(map[string]bool)
	live := requirements{required: make(map[testKey]bool)}
	live.requireReferences(true)

	for _, pkg := range standard.list(t) {
		checkExampleImports(t, pkg)
		checkRecordedComparisons(t, pkg, req, live)
		if pkg.ImportPath == "github.com/mbriggs/grail/mailer" {
			checkMailImports(t, pkg.Deps)
		}
		files := slices.Concat(pkg.TestGoFiles, pkg.XTestGoFiles)
		if len(files) == 0 {
			t.Errorf("%s needs a direct test file", pkg.ImportPath)
		}
		if !covered[pkg.ImportPath] {
			t.Errorf("%s has tests but no required regression", pkg.ImportPath)
		}
		for _, file := range files {
			checkHistories(t, req, pkg.ImportPath, filepath.Join(pkg.Dir, file), declared)
		}
	}
	checkCampfireCutover(t, "campfire-reference.txt", 137, declared)
	checkReferenceInventory(t, declared)
	for line := range strings.Lines(references) {
		delete(declared, strings.Fields(line)[0])
	}
	for name := range declared {
		if !required[name] {
			t.Errorf("unregistered test %s%s", modulePrefix, name)
		}
	}
}

// Each recorded Rails result backs a mandatory Go test and a live
// comparison. Losing either could leave an old recording unchallenged.
func checkRecordedComparisons(t *testing.T, pkg listedPackage, standalone, live requirements) {
	t.Helper()
	dir := filepath.Join(pkg.Dir, "testdata", "rails")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		test, ok := strings.CutSuffix(entry.Name(), ".out")
		if !ok {
			continue
		}
		key := testKey{pkg.ImportPath, test}
		if !standalone.required[key] || !live.references[referenceUse{key, "GRAIL_RAILS_ROOT"}] {
			t.Errorf("%s has a recording but is missing from required.txt or references.txt", localName(key))
		}
	}
}

func checkReferenceInventory(t *testing.T, tests map[string]bool) {
	t.Helper()
	counts := make(map[string]int)
	var last string
	for line := range strings.Lines(references) {
		fields := strings.Fields(line)
		if len(fields) < 2 || !tests[fields[0]] || fields[0] <= last {
			t.Fatalf("references.txt needs sorted unique package.Test names and dependencies, got %q", line)
		}
		last = fields[0]
		for i, name := range fields[1:] {
			if referenceMinimum[name] == 0 || i > 0 && name <= fields[i] {
				t.Fatalf("references.txt: invalid or unsorted dependencies for %s: %v", last, fields[1:])
			}
			counts[name]++
		}
	}
	for name, minTests := range referenceMinimum {
		if counts[name] < minTests {
			t.Errorf("references.txt lists %d tests for %s, want at least %d", counts[name], name, minTests)
		}
	}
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
	data := readContract(t, filepath.Join("testdata", file))
	seen := make(map[string]bool)
	for i, line := range strings.Split(data, "\n") {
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

func checkHistories(t *testing.T, req requirements, pkg, path string, declared map[string]bool) {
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
			declared[localName(key)] = true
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
