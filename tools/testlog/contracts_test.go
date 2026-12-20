package testlog

import (
	"encoding/json/v2"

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

func readContract(t *testing.T, name string) string {
	t.Helper()
	//nolint:gosec // Paths come from checked-in verification manifests.
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type suite map[string]string

func TestVerificationContracts(t *testing.T) {
	t.Run("leak check exit status", checkLeakExit)
	t.Run("fixed field order", checkFixedLayouts)
	manifest := map[string]suite{}
	for line := range strings.Lines(readContract(t, "contracts.txt")) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		pkg := fields[0]
		if manifest[pkg] != nil {
			t.Fatalf("duplicate package %s", pkg)
		}
		layers := suite{}
		for _, field := range fields[1:] {
			key, value, assigned := strings.Cut(field, "=")
			if layers[key] != "" {
				t.Fatalf("duplicate %s contract for %s", key, pkg)
			}
			switch key {
			case "fuzz", "leak":
				if assigned {
					t.Fatal(field)
				}
				value = "yes"
			case "pg", "sqlite", "parity", "transport", "fault", "crash", "binary", "formal", "model":
				if value == "" {
					t.Fatal(field)
				}
			default:
				t.Fatalf("unknown contract %s", field)
			}
			layers[key] = value
		}
		manifest[pkg] = layers
	}
	// Required roles are independent of the evidence names. Deleting the
	// last suite and regenerating the matrix must not silently drop a gate.
	for role, members := range map[string]string{
		"pg sqlite parity fault": "record job cache cable migrate schema mailbox mailer/deliveries internal/testdb",
		"sqlite fault":           "internal/sqlrow internal/sqlitejob",
		"transport leak":         "web actioncable publichttp webpush mailer mailbox internal/fault",
		"binary":                 "storage/media migrate",
		"fault":                  "internal/sourcefile storage examples/campfire/chat web webpush publichttp actioncable mailer internal/fault",
		"crash":                  "job migrate internal/sourcefile examples/sqlite examples/campfire/web examples/campfire/chat storage",
		"model":                  "actioncable arel cache cable examples/campfire/chat job job/sqlite migrate record recordgen",
		"fuzz":                   "actioncable arel cable cache calendar cmd/grail examples/campfire/imports examples/campfire/opengraph examples/sqlite internal/errtree internal/formkey internal/forwarded internal/keycmp internal/keyring internal/localpath internal/mailid internal/view job mailbox mailer migrate params publichttp record/sqlite recordgen richtext schema/sqlite signed storage web webpush",
		"formal":                 "actioncable cable cache internal/sqlitejob job",
	} {
		for pkg := range strings.FieldsSeq(members) {
			for layer := range strings.FieldsSeq(role) {
				if manifest[pkg][layer] == "" {
					t.Errorf("%s needs a %s contract", pkg, layer)
				}
			}
		}
	}
	required, err := parseRequirements(standalone(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var packages []string
	tests := map[string]bool{}
	for name, pkg := range standard.list(t) {
		layers, ok := manifest[name]
		if !ok {
			t.Fatalf("declare %s in contracts.txt", name)
		}
		packages = append(packages, name)
		checkPackageContracts(t, pkg, layers, tests)
	}
	if len(packages) != len(manifest) {
		t.Fatal("contracts.txt contains packages outside go list github.com/mbriggs/grail/...")
	}
	for pkg, layers := range manifest {
		for key, value := range layers {
			switch key {
			case "leak", "fuzz":
				continue
			case "formal":
				dir := filepath.Join("../..", pkg, "testdata/formal")
				files, globErr := filepath.Glob(filepath.Join(dir, "*.tla"))
				if globErr != nil {
					t.Fatal(globErr)
				}
				var declared []string
				for model := range strings.SplitSeq(value, ",") {
					declared = append(declared, filepath.Join(dir, model+".tla"))
					readContract(t, filepath.Join(dir, model+".cfg"))
				}
				slices.Sort(declared)
				if !slices.Equal(files, declared) {
					t.Errorf("%s formal models: found %v, declared %v", pkg, files, declared)
				}
			default:
				for entry := range strings.SplitSeq(value, ",") {
					test := contractTest(pkg, entry)
					owner := strings.TrimPrefix(test.Package, modulePrefix)
					if !tests[owner+"."+test.Test] || !required.required[test] {
						t.Errorf("%s %s needs required test %s.%s", pkg, key, owner, test.Test)
					}
				}
			}
		}
	}
	checkMutations(t, manifest, tests)
	checkEntrypoints(t, manifest)
}

func checkPackageContracts(t *testing.T, pkg listedPackage, layers suite, tests map[string]bool) {
	t.Helper()
	name := strings.TrimPrefix(pkg.ImportPath, modulePrefix)
	var spawns, leak, fuzz bool
	files := slices.Concat(pkg.GoFiles, pkg.TestGoFiles, pkg.XTestGoFiles)
	for _, path := range files {
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(pkg.Dir, path), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(path, "_test.go") {
			for node := range ast.Preorder(file) {
				switch x := node.(type) {
				case *ast.GoStmt:
					spawns = true
				case *ast.CallExpr:
					if sel, ok := x.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Go" || sel.Sel.Name == "AfterFunc") {
						spawns = true
					}
				}
			}
			continue
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			id := fn.Name.Name
			tests[name+"."+id] = true
			if id == "TestMain" {
				leak = exitsWithLeakStatus(file, fn)
			}
			if strings.HasPrefix(id, "Fuzz") {
				fuzz = true
				seedPaths(t, pkg, id)

			}
		}
	}
	if fuzz != (layers["fuzz"] != "") {
		t.Errorf("%s fuzz contract disagrees with its targets", name)
	}
	if spawns && !leak || leak != (layers["leak"] != "") {
		t.Errorf("%s needs a declared TestMain using testcases.Run", name)
	}
}

func seedPaths(t *testing.T, pkg listedPackage, id string) []string {
	t.Helper()
	dir := filepath.Join(pkg.Dir, "testdata", "fuzz", id)
	seeds, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, seed := range seeds {
		if strings.HasPrefix(seed.Name(), ".") {
			continue
		}
		if !seed.Type().IsRegular() || !strings.HasPrefix(readContract(t, filepath.Join(dir, seed.Name())), "go test fuzz v1\n") {
			t.Errorf("%s/%s is not a Go fuzz seed", dir, seed.Name())
			continue
		}
		paths = append(paths, strings.TrimPrefix(pkg.ImportPath, modulePrefix)+"/testdata/fuzz/"+id+"/"+seed.Name())
	}
	if len(paths) == 0 {
		t.Errorf("%s.%s needs a committed corpus in %s", pkg.ImportPath, id, dir)
	}
	return paths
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

func checkLeakExit(t *testing.T) {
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

// Check the overlay inputs on every pull request. The nightly job also
// runs each test before and after the substitution and checks its message.
func checkMutations(t *testing.T, manifest map[string]suite, tests map[string]bool) {
	t.Helper()
	var cases [][5]string
	if err := json.Unmarshal([]byte(readContract(t, "../mutations/cases.json")), &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("empty mutation inventory")
	}

	seen := map[[3]string]bool{}
	for _, row := range cases {
		file, label, before, after, message := row[0], row[1], row[2], row[3], row[4]
		pkg := filepath.ToSlash(filepath.Dir(file))
		if !filepath.IsLocal(file) || filepath.ToSlash(filepath.Clean(file)) != file || !strings.HasSuffix(file, ".go") || manifest[pkg] == nil {
			t.Errorf("invalid mutation source %q", file)
			continue
		}

		if !tests[label] {
			t.Errorf("mutation of %s needs a required standalone test, got %q", file, label)
		}
		key := [3]string{file, before, after}
		if seen[key] || before == after || strings.TrimSpace(message) == "" {
			t.Errorf("duplicate or ineffective mutation in %s for %s", file, label)
		}
		seen[key] = true
		if n := strings.Count(readContract(t, filepath.Join("../..", file)), before); n != 1 {
			t.Errorf("%s: %s mutation matched %d times, want exactly one occurrence of %q", file, label, n, before)
		}
	}
}

func checkEntrypoints(t *testing.T, manifest map[string]suite) {
	t.Helper()
	var last string
	for _, key := range strings.Fields(readContract(t, "../crap/zero.txt")) {
		if key <= last {
			t.Errorf("zero.txt must contain sorted, unique entrypoints: %s after %s", key, last)
		}
		last = key
		path, fn, _ := strings.Cut(key, ":")
		pkg := filepath.ToSlash(filepath.Dir(path))
		if fn != "main" || manifest[pkg] == nil || !hasEntrypoint(t, path) {
			t.Errorf("only existing main entrypoints may remain uncovered: %s", key)
		}
	}
}

func hasEntrypoint(t *testing.T, path string) bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("../..", path), nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "main" && file.Name.Name == "main" {
			return true
		}
	}
	return false
}
