package testlog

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

func TestVerificationInventory(t *testing.T) {
	declared := map[string]bool{}
	live := requirements{required: map[testKey]bool{}}
	if err := live.requireReferences(true, false); err != nil {
		t.Fatal(err)
	}
	for _, pkg := range standard.list(t) {
		checkExampleImports(t, pkg)
		if pkg.ImportPath == modulePrefix+"mailer" {
			checkMailImports(t, pkg.Deps)
		}
		files := slices.Concat(pkg.TestGoFiles, pkg.XTestGoFiles)
		if len(files) == 0 {
			t.Errorf("%s needs a direct test file", pkg.ImportPath)
		}
		for _, file := range files {
			checkHistories(t, pkg.ImportPath, filepath.Join(pkg.Dir, file), declared)
		}
		checkRecordedComparisons(t, pkg, declared, live)
	}
	checkCampfireCutover(t, "campfire.txt", 68, declared)
	checkCampfireCutover(t, "campfire-reference.txt", 137, declared)
	checkReferenceInventory(t, declared)
}

// Each recorded Rails result backs a mandatory Go test and a live
// comparison. Losing either could leave an old recording unchallenged.
func checkRecordedComparisons(t *testing.T, pkg listedPackage, declared map[string]bool, live requirements) {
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
		if !declared[localName(key)] || !live.references[referenceUse{key, "GRAIL_RAILS_ROOT"}] {
			t.Errorf("%s has a recording but is missing from test source or the source inventory", localName(key))
		}
	}
}

func checkReferenceInventory(t *testing.T, tests map[string]bool) {
	t.Helper()
	counts := make(map[string]int)
	entries, err := inventory()
	if err != nil {
		t.Fatal(err)
	}
	for key, entry := range entries {
		if !tests[key] {
			t.Errorf("reference outside an active test: %s", key)
		}
		// The name decides whether a test may skip before a commit and runs against the live tools.
		_, name, _ := strings.Cut(key, ".")
		if !strings.HasPrefix(name, "TestRails") && !strings.HasPrefix(name, "TestSolid") && !browserTest(name) {
			t.Errorf("%s uses %v, so its name must start with TestRails, TestSolid or TestBrowser", key, entry.uses)
		}
		if slices.Contains(entry.uses, "GRAIL_PLAYWRIGHT") != browserTest(name) {
			t.Errorf("%s uses %v: only a TestBrowser may open a browser", key, entry.uses)
		}
		if crossTest(name) && !slices.Contains(entry.uses, "GRAIL_PLAYWRIGHT") {
			t.Errorf("%s needs a live browser", key)
		}
		for _, name := range entry.uses {
			if referenceMinimum[name] == 0 {
				t.Errorf("%s: unknown reference %s", key, name)
			}
			counts[name]++
		}
	}
	for name, minTests := range referenceMinimum {
		if counts[name] < minTests {
			t.Errorf("the source inventory lists %d tests for %s, want at least %d", counts[name], name, minTests)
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

func checkHistories(t *testing.T, pkg, path string, declared map[string]bool) {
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
