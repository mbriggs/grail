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

// TestVerificationContracts keeps package discovery and the public matrix in
// sync. The test log verifies that required regressions actually run.
func TestVerificationContracts(t *testing.T) {
	data, err := os.ReadFile("required.txt")
	if err != nil {
		t.Fatal(err)
	}
	req, err := parseRequirements(string(data), 1)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "list", "-json=Dir,ImportPath,TestGoFiles,XTestGoFiles", "./...")
	cmd.Dir = "../.."
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var pkg listedPackage
		if err := dec.Decode(&pkg); err != nil {
			t.Fatal(err)
		}
		name := strings.TrimPrefix(pkg.ImportPath, "github.com/mbriggs/grail/")
		top, _, _ := strings.Cut(name, "/")
		if top == "cmd" || top == "tools" || strings.Contains("/"+name+"/", "/internal/") {
			continue
		}
		var required, fuzz int
		for _, path := range slices.Concat(pkg.TestGoFiles, pkg.XTestGoFiles) {
			file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(pkg.Dir, path), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil {
					continue
				}
				if req.required[testKey{pkg.ImportPath, fn.Name.Name}] {
					required++
				}
				if strings.HasPrefix(fn.Name.Name, "Fuzz") {
					fuzz++
				}
			}
		}
		rows = append(rows, fmt.Sprintf("| [%s](%s/) | %d | %d |", name, name, required, fuzz))
	}
	slices.Sort(rows)
	const intro = "# Verification matrix\n\n" +
		"Counts cover tests declared in each public library package. The [required inventory](tools/testlog/required.txt) also checks examples, tools, the CLI and internal packages. Integration tests in other packages count under their owner. See [verification commands](CORRECTNESS.md) and [historical results](docs/archive/COVERAGE-HISTORY.md).\n\n" +
		"Refresh with `GRAIL_UPDATE_MATRIX=1 go test ./tools/testlog -run '^TestVerificationContracts$' -count=1`.\n\n" +
		"| Package | Required regressions | Fuzz targets |\n|---|---:|---:|\n"
	matrix := intro + strings.Join(rows, "\n") + "\n"
	const path = "../../VERIFICATION_MATRIX.md"
	if os.Getenv("GRAIL_UPDATE_MATRIX") == "1" {
		if err := os.WriteFile(path, []byte(matrix), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != matrix {
		t.Error("VERIFICATION_MATRIX.md is stale, regenerate with GRAIL_UPDATE_MATRIX=1")
	}
}
