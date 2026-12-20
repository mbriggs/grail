package testlog

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// These declarations have an external field order. Protect it independently
// of the lint setting that keeps fieldalignment from suggesting a rewrite.
func checkFixedLayouts(t *testing.T) {
	lines := strings.Split(strings.TrimSpace(readContract(t, "layouts.txt")), "\n")
	if len(lines) == 0 || !slices.IsSorted(lines) {
		t.Fatal("expected a sorted, nonempty list of fixed layouts")
	}
	lint := readContract(t, "../../.golangci.yml")
	if strings.Count(lint, "text: '^fieldalignment:") != len(lines) {
		t.Fatal("expected one lint rule per fixed layout")
	}
	seen := make(map[string]bool)
	for _, line := range lines {
		parts := strings.Fields(line)
		if len(parts) < 3 || !filepath.IsLocal(parts[0]) {
			t.Fatalf("invalid fixed layout %q", line)
		}
		path, name := parts[0], parts[1]
		id := path + " " + name
		if seen[id] {
			t.Fatal("duplicate fixed layout", id)
		}
		seen[id] = true
		if rule := layoutRule(path, name); !strings.Contains(lint, rule+"\n") {
			t.Errorf("expected a narrowly scoped .golangci.yml rule for %s\n%s", id, rule)
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("../..", path), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		got := layoutFields(t, file, name)
		if !slices.Equal(got, parts[2:]) {
			t.Errorf("%s field order changed from %v to %v", id, parts[2:], got)
		}
	}
}

func layoutRule(path, name string) string {
	source := ""
	if _, nested, ok := strings.Cut(name, "."); ok {
		name = "struct"
		source = ", source: '^\\s*" + regexp.QuoteMeta(nested) + "\\s+struct \\{'"
	}
	return fmt.Sprintf("      - {linters: [govet], path: '^%s$', text: '^fieldalignment: %s has '%s}", regexp.QuoteMeta(path), regexp.QuoteMeta(name), source)
}

func layoutFields(t *testing.T, file *ast.File, name string) []string {
	t.Helper()
	outer, inner, nested := strings.Cut(name, ".")
	for node := range ast.Preorder(file) {
		spec, ok := node.(*ast.TypeSpec)
		if !ok || spec.Name.Name != outer {
			continue
		}
		st, ok := spec.Type.(*ast.StructType)
		if !ok {
			continue
		}
		if nested {
			st = nestedLayout(st, inner)
			if st == nil {
				continue
			}
		}
		var names []string
		for _, field := range st.Fields.List {
			if len(field.Names) == 0 {
				id, ok := field.Type.(*ast.Ident)
				if !ok {
					t.Fatalf("unexpected embedding in %s", name)
				}
				names = append(names, id.Name)
			}
			for _, id := range field.Names {
				names = append(names, id.Name)
			}
		}
		return names
	}
	t.Fatalf("missing fixed layout %s", name)
	return nil
}

func nestedLayout(st *ast.StructType, name string) *ast.StructType {
	for _, field := range st.Fields.List {
		if len(field.Names) == 1 && field.Names[0].Name == name {
			inner, _ := field.Type.(*ast.StructType)
			return inner
		}
	}
	return nil
}
