package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSystemMap(t *testing.T) {
	doc, err := os.ReadFile("../../DESIGN.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(doc), "### System map\n")
	if !ok {
		t.Fatal("missing system map")
	}
	section, _, _ = strings.Cut(section, "\n### ")
	mapped := map[string]bool{}
	for line := range strings.Lines(section) {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		names, _, _ := strings.Cut(line[2:], " |")
		for name := range strings.SplitSeq(names, ", ") {
			name = strings.Trim(name, "`")
			if mapped[name] {
				t.Errorf("duplicate system map entry for %s", name)
			}
			mapped[name] = true
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "list", "./...")
	cmd.Dir = "../.."
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for path := range strings.FieldsSeq(string(out)) {
		name := strings.TrimPrefix(path, "github.com/mbriggs/grail/")
		if strings.Contains("/"+name+"/", "/internal/") || strings.HasPrefix(name, "tools/") {
			continue
		}
		if !mapped[name] {
			t.Errorf("missing %s in DESIGN.md", name)
		}
		if _, err := os.Stat(filepath.Join("../..", name, "README.md")); err != nil {
			t.Error(err)
		}
		delete(mapped, name)
	}
	for name := range mapped {
		t.Errorf("unknown package %s in DESIGN.md", name)
	}
}

// Check repository links in maintained docs. The executable Guides catalog
// checks its own routes. Historical studies describe paths in older checkouts.
func TestDocumentationPaths(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	link := regexp.MustCompile(`\]\(([^()#?[:space:]]+\.(?:md|go|sql|rb|txt)|(?:\.{1,2}/)+[[:alnum:]_./-]+)(?:#[^)]*)?\)`)
	for _, pattern := range []string{"*.md", "docs/*.md", "docs/research/*.md", "*/README.md", "*/*/README.md"} {
		paths, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			//nolint:gosec // Only checked-in documentation globs are used.
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, parts := range link.FindAllStringSubmatch(string(data), -1) {
				target := parts[1]
				if strings.Contains(target, ":") || strings.HasPrefix(target, "/") {
					continue
				}
				resolved := filepath.Join(filepath.Dir(path), target)
				rel, err := filepath.Rel(root, resolved)
				if err != nil || !filepath.IsLocal(rel) {
					t.Errorf("%s links outside the checkout to %s", path, target)
					continue
				}
				//nolint:gosec // The relative path passed IsLocal above.
				if _, err := os.Stat(resolved); err != nil {
					t.Errorf("%s: %v", path, err)
				}
			}
		}
	}
}
