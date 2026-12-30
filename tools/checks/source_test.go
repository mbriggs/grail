package checks

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name) //nolint:gosec // The checks name every file.
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPackages(t *testing.T) {
	for _, pkg := range standard.list(t) {
		checkExampleImports(t, pkg)
		if len(pkg.TestGoFiles)+len(pkg.XTestGoFiles) == 0 {
			t.Errorf("%s needs a direct test file", pkg.ImportPath)
		}
		checkSource(t, pkg)
		recordings, err := filepath.Glob(filepath.Join(pkg.Dir, "testdata/rails/*.out"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range recordings {
			name := strings.TrimSuffix(filepath.Base(path), ".out")
			if !slices.ContainsFunc(slices.Concat(pkg.TestGoFiles, pkg.XTestGoFiles), func(file string) bool {
				return strings.Contains(read(t, filepath.Join(pkg.Dir, file)), "\nfunc "+name+"(")
			}) {
				t.Errorf("%s has a recorded result for %s, but no such test", pkg.ImportPath, name)
			}
		}
	}
}

// checkSource wants a leak check in a package that starts goroutines, and saved inputs for
// each fuzz target.
func checkSource(t *testing.T, pkg listedPackage) {
	t.Helper()
	var starts, leak bool
	for _, path := range slices.Concat(pkg.GoFiles, pkg.TestGoFiles, pkg.XTestGoFiles) {
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(pkg.Dir, path), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(path, "_test.go") {
			starts = starts || startsGoroutines(file)
			continue
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			if fn.Name.Name == "TestMain" {
				leak = exitsWithLeakStatus(file, fn)
			}
			if strings.HasPrefix(fn.Name.Name, "Fuzz") {
				checkSeeds(t, pkg, fn.Name.Name)
			}
		}
	}
	if starts && !leak {
		t.Errorf("%s starts goroutines, so it needs a TestMain that ends with os.Exit(testcases.Run(m, ...))", pkg.ImportPath)
	}
}

func startsGoroutines(file *ast.File) bool {
	for node := range ast.Preorder(file) {
		switch x := node.(type) {
		case *ast.GoStmt:
			return true
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Go" || sel.Sel.Name == "AfterFunc") {
				return true
			}
		}
	}
	return false
}

func checkSeeds(t *testing.T, pkg listedPackage, id string) {
	t.Helper()
	dir := filepath.Join(pkg.Dir, "testdata", "fuzz", id)
	seeds, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, seed := range seeds {
		if strings.HasPrefix(seed.Name(), ".") {
			continue
		}
		found = true
		if !seed.Type().IsRegular() || !strings.HasPrefix(read(t, filepath.Join(dir, seed.Name())), "go test fuzz v1\n") {
			t.Errorf("%s/%s is not a Go fuzz seed", dir, seed.Name())
		}
	}
	if !found {
		t.Errorf("%s.%s needs a committed corpus in %s", pkg.ImportPath, id, dir)
	}
}

// Detect the terminal os.Exit(testcases.Run(m, ...)). Merely calling Run
// and dropping its result makes a leak look like a successful test process.
func exitsWithLeakStatus(file *ast.File, fn *ast.FuncDecl) bool {
	if fn.Body == nil || len(fn.Body.List) == 0 || len(fn.Type.Params.List) != 1 || len(fn.Type.Params.List[0].Names) != 1 {
		return false
	}
	last, ok := fn.Body.List[len(fn.Body.List)-1].(*ast.ExprStmt)
	if !ok {
		return false
	}
	exit := importedCall(file, last.X, "os", "Exit")
	if exit == nil || len(exit.Args) != 1 {
		return false
	}
	run := importedCall(file, exit.Args[0], modulePrefix+"internal/testcases", "Run")
	if run == nil || len(run.Args) != 2 {
		return false
	}
	m, ok := run.Args[0].(*ast.Ident)
	return ok && m.Name == fn.Type.Params.List[0].Names[0].Name
}

func importedCall(file *ast.File, expr ast.Expr, pkg, name string) *ast.CallExpr {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return nil
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return nil
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return nil
	}
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || path != pkg {
			continue
		}
		alias := filepath.Base(path)
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		if alias == id.Name {
			return call
		}
	}
	return nil
}

func TestLeakExit(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{"os.Exit(check.Run(m, nil))", true},
		{"check.Run(m, nil)", false},
		{"if false { os.Exit(check.Run(m, nil)) }", false},
		{"os.Exit(testcases.Run(m, nil))", false},
		{"os.Exit(check.Run(other, nil))", false},
		{"os.Exit(m.Run())", false},
	} {
		src := `package fixture
import ("os"; check "github.com/mbriggs/grail/internal/testcases"; "example.com/testcases")
func TestMain(m *testing.M) {` + tc.body + `}`
		file, err := parser.ParseFile(token.NewFileSet(), "leaks_test.go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if exitsWithLeakStatus(file, file.Decls[1].(*ast.FuncDecl)) != tc.ok {
			t.Errorf("wrong leak check result for %s", tc.body)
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
