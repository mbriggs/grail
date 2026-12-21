package testlog

import (
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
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
	for name := range standard.list(t) {
		if strings.Contains("/"+name+"/", "/internal/") || strings.HasPrefix(name, "tools/") || strings.HasPrefix(name, "examples/") {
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
	root, err := os.OpenRoot("../..")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	docs := root.FS()
	// A generic call such as errors.AsType[T](err) looks like a link.
	code := regexp.MustCompile("(?ms)^```.*?^```|`[^`\\n]*`")
	link := regexp.MustCompile(`\]\(([^()#?\s]*)(?:\?[^#)\s]*)?(?:#([^)\s]+))?\)`)
	anchors := map[string]map[string]bool{}
	for _, pattern := range []string{"*.md", "docs/*.md", "docs/research/*.md", "*/README.md", "*/*/README.md"} {
		files, err := fs.Glob(docs, pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			data, err := fs.ReadFile(docs, file)
			if err != nil {
				t.Fatal(err)
			}
			for _, parts := range link.FindAllStringSubmatch(code.ReplaceAllString(string(data), ""), -1) {
				target, fragment := parts[1], parts[2]
				if strings.Contains(target, ":") || strings.HasPrefix(target, "/") {
					continue
				}
				resolved := file
				if target != "" {
					resolved = path.Join(path.Dir(file), target)
				}
				if _, err := fs.Stat(docs, resolved); err != nil {
					t.Errorf("%s: %v", file, err)
					continue
				}
				if fragment == "" || path.Ext(resolved) != ".md" {
					continue
				}
				if anchors[resolved] == nil {
					anchors[resolved] = headingIDs(t, docs, resolved)
				}
				if !anchors[resolved][fragment] {
					t.Errorf("%s links to missing heading %s#%s", file, resolved, fragment)
				}
			}
		}
	}
}

// Local links use simple Markdown headings or explicit Guides IDs.
func headingIDs(t *testing.T, docs fs.FS, file string) map[string]bool {
	t.Helper()
	data, err := fs.ReadFile(docs, file)
	if err != nil {
		t.Fatal(err)
	}
	heading := regexp.MustCompile(`(?m)^#{1,6} +(.+?)(?: +\{#([^}]+)\})?$`)
	punctuation := regexp.MustCompile(`[^a-z0-9_ -]`)
	ids := map[string]bool{}
	for _, match := range heading.FindAllStringSubmatch(string(data), -1) {
		id := match[2]
		if id == "" {
			title := punctuation.ReplaceAllString(strings.ToLower(strings.TrimSpace(match[1])), "")
			id = strings.ReplaceAll(title, " ", "-")
		}
		ids[id] = true
	}
	return ids
}

// Type aliases can compile fluent queries while hiding their entire method
// set from go doc and pkg.go.dev. Check the documentation a reader sees.
func TestArelBuilderDocumentation(t *testing.T) {
	checkDocMethods(t, "arel", "Select.Where Select.Order Select.Limit Select.Join Select.GroupBy Select.Build Column.Eq Column.Set Expr.As Expr.Add Join.Left Join.And Predicate.Or Mutation.Returning Argument.Equal")
}

func TestRecordDocumentation(t *testing.T) {
	checkDocMethods(t, "record", "Collection.Preload Collection.Excluding Collection.FindMany Collection.GroupBy Table.Find Table.InsertAll Association.WithInverse StoreFor.ForOwner")
}

func checkDocMethods(t *testing.T, name, methods string) {
	t.Helper()
	pkg := standard.list(t)[name]
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range pkg.GoFiles {
		file, err := parser.ParseFile(fset, filepath.Join(pkg.Dir, name), nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	docs, err := doc.NewFromFiles(fset, files, pkg.ImportPath)
	if err != nil {
		t.Fatal(err)
	}
	visible := make(map[string]bool)
	for _, typ := range docs.Types {
		// go/doc keeps interface methods in the declaration itself.
		for _, spec := range typ.Decl.Specs {
			if body, ok := spec.(*ast.TypeSpec).Type.(*ast.InterfaceType); ok {
				for _, field := range body.Methods.List {
					for _, id := range field.Names {
						visible[typ.Name+"."+id.Name] = true
					}
				}
			}
		}
		for _, method := range typ.Methods {
			visible[typ.Name+"."+method.Name] = true
		}
	}
	for _, method := range strings.Fields(methods) {
		if !visible[method] {
			t.Errorf("missing documented method %s.%s", name, method)
		}
	}
}
