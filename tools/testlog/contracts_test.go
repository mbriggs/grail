package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const modulePrefix = "github.com/mbriggs/grail/"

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
			case "pg", "sqlite", "transport", "fault", "binary", "formal", "model":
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
		"pg sqlite fault": "record job cache cable migrate schema mailbox mailer/deliveries",
		"transport leak":  "web actioncable publichttp webpush mailer mailbox",
		"binary":          "storage/media migrate",
		"model":           "cache cable job record",
		"fuzz":            "actioncable arel cable cache calendar cmd/grail examples/campfire/imports examples/campfire/opengraph examples/sqlite internal/errtree internal/formkey internal/forwarded internal/keycmp internal/keyring internal/localpath internal/mailid internal/view job mailbox mailer migrate params publichttp record/sqlite recordgen richtext schema/sqlite signed storage web webpush",
		"formal":          "actioncable internal/sqlitejob",
	} {
		for pkg := range strings.FieldsSeq(members) {
			for layer := range strings.FieldsSeq(role) {
				if manifest[pkg][layer] == "" {
					t.Errorf("%s needs a %s contract", pkg, layer)
				}
			}
		}
	}
	required, err := parseRequirements(readContract(t, "required.txt"), 1)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "list", "-json=Dir,ImportPath,GoFiles,TestGoFiles,XTestGoFiles", "github.com/mbriggs/grail/...")
	cmd.Dir = "../.."
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var packages, targets []string
	tests := map[string]bool{}
	for dec.More() {
		var pkg listedPackage
		if err := dec.Decode(&pkg); err != nil {
			t.Fatal(err)
		}
		name := strings.TrimPrefix(pkg.ImportPath, modulePrefix)
		layers, ok := manifest[name]
		if !ok {
			t.Fatalf("declare %s in contracts.txt", name)
		}
		packages = append(packages, name)
		checkPackageContracts(t, pkg, layers, tests, &targets)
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
				for model := range strings.SplitSeq(value, ",") {
					for _, ext := range []string{".cfg", ".tla"} {
						readContract(t, filepath.Join("../..", pkg, "testdata/formal", model+ext))
					}
				}
			default:
				owner, name, qualified := strings.Cut(value, ".")
				if !qualified {
					owner, name = pkg, value
				}
				if !tests[owner+"."+name] || !required.required[testKey{modulePrefix + owner, name}] {
					t.Errorf("%s %s needs required test %s.%s", pkg, key, owner, name)
				}
			}
		}
	}
	slices.Sort(targets)
	if got := strings.Join(targets, "\n") + "\n"; got != readContract(t, "fuzz.txt") {
		t.Error("fuzz.txt differs from the package targets")
	}
	slices.Sort(packages)
	checkMatrix(t, packages, manifest, targets)
}

func checkPackageContracts(t *testing.T, pkg listedPackage, layers suite, tests map[string]bool, targets *[]string) {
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
				for node := range ast.Preorder(fn.Body) {
					if call, ok := node.(*ast.CallExpr); ok {
						if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Run" {
							if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == "testcases" {
								leak = true
							}
						}
					}
				}
			}
			if strings.HasPrefix(id, "Fuzz") {
				fuzz = true
				*targets = append(*targets, pkg.ImportPath+"\t"+id)
				dir := filepath.Join(pkg.Dir, "testdata", "fuzz", id)
				seeds, err := os.ReadDir(dir)
				if err != nil || !slices.ContainsFunc(seeds, func(e os.DirEntry) bool { return e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".") }) {
					t.Errorf("%s.%s needs a committed corpus in %s", name, id, dir)
				}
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

func checkMatrix(t *testing.T, packages []string, manifest map[string]suite, targets []string) {
	counts := map[string]int{}
	for _, target := range targets {
		counts[strings.TrimPrefix(strings.Split(target, "\t")[0], modulePrefix)]++
	}
	zeros := map[string]int{}
	for _, key := range strings.Fields(readContract(t, "../crap/zero.txt")) {
		path, fn, _ := strings.Cut(key, ":")
		if fn != "main" {
			t.Errorf("only entrypoints may remain uncovered: %s", key)
		}
		zeros[filepath.ToSlash(filepath.Dir(path))]++
	}
	var b strings.Builder
	b.WriteString("# Verification matrix\n\n")
	b.WriteString("This table covers public library packages. Full verification also checks CLI, internal, tool and example packages. A check marks a required suite in [contracts.txt](tools/testlog/contracts.txt). A dash means no suite is registered for that layer. PG and SQLite mark engine coverage independently. Fuzz counts [targets](tools/testlog/fuzz.txt) with committed seeds. Zero counts reviewed [baseline entries](tools/crap/zero.txt). Use `bin/verify report --zero-cov` for measured coverage.\n\n")
	b.WriteString("See [verification commands](CORRECTNESS.md) and the [evidence and limitations](docs/archive/COVERAGE-HISTORY.md). Refresh with `GRAIL_UPDATE_MATRIX=1 go test ./tools/testlog -run '^TestVerificationContracts$' -count=1`.\n\n")
	b.WriteString("| Package | PG | SQLite | Fault | Transport | Binary | Fuzz | Leak | Model | Formal | Zero |\n|---|---|---|---|---|---|---:|---|---|---|---:|\n")
	for _, pkg := range packages {
		top, _, _ := strings.Cut(pkg, "/")
		if top == "cmd" || top == "examples" || top == "tools" || top == "internal" || strings.Contains(pkg, "/internal/") {
			continue
		}
		fmt.Fprintf(&b, "| `%s` |", pkg)
		for _, key := range []string{"pg", "sqlite", "fault", "transport", "binary", "fuzz", "leak", "model", "formal"} {
			mark := "—"
			if manifest[pkg][key] != "" {
				mark = "✓"
			}
			if key == "fuzz" {
				mark = fmt.Sprint(counts[pkg])
			}
			fmt.Fprintf(&b, " %s |", mark)
		}
		fmt.Fprintf(&b, " %d |\n", zeros[pkg])
	}
	const path = "../../VERIFICATION_MATRIX.md"
	if os.Getenv("GRAIL_UPDATE_MATRIX") == "1" && !t.Failed() {
		if err := os.WriteFile(path, []byte(b.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if b.String() != readContract(t, path) {
		t.Error("VERIFICATION_MATRIX.md is stale, regenerate with GRAIL_UPDATE_MATRIX=1")
	}
}
