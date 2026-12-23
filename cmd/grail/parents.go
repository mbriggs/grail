package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jinzhu/inflection"
	"github.com/mbriggs/grail/recordgen"
)

// SQLite accepts a foreign key to a missing table, and the generated Go then
// fails to compile. Look for each parent before writing any files. It can come
// from generated records or from a migration that hasn't run yet.
func (c cli) checkParents(r *resource, migrations string, cfg packages) error {
	helpers, err := c.exampleHelpers(r.Table + "_test.go")
	if err != nil {
		return err
	}
	if helpers[r.Example()] {
		return fmt.Errorf("a test under web already declares %s. Delete it, since this scaffold writes its own", r.Example())
	}
	for i := range r.References {
		ref := &r.References[i]
		table := inflection.Plural(strings.TrimSuffix(ref.Column, "_id"))
		if table == r.Table {
			return fmt.Errorf("%s cannot require a parent of its own kind, add a nullable %s in a migration", r.Table, ref.Column)
		}
		found, err := c.hasTable(table, migrations, cfg)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%s refers to %s, but no migration creates that table. Generate it first", ref.Column, table)
		}
		ref.Placeholder = !helpers[ref.Example]
	}
	return nil
}

func (c cli) hasTable(table, migrations string, cfg packages) (bool, error) {
	i, err := cfg.owner(table)
	if err != nil {
		return false, err
	}
	src, err := os.ReadFile(c.path(cfg.Records[i].Output))
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	declared := regexp.MustCompile(`(?m)^(var\s+|\s+)` + recordgen.RelationName(table) + `\s*=`)
	if declared.Match(src) {
		return true, nil
	}
	created := regexp.MustCompile(`(?i)(\bcreate\s+table\s+(if\s+not\s+exists\s+)?|\brename\s+to\s+)("?\w+"?\.)?"?` + regexp.QuoteMeta(table) + `\b`)
	files, err := filepath.Glob(filepath.Join(migrations, "*.sql"))
	if err != nil {
		return false, err
	}
	for _, name := range files {
		src, err := os.ReadFile(name) //nolint:gosec // The application owns its migration directory.
		if err != nil {
			return false, err
		}
		if created.Match(src) {
			return true, nil
		}
	}
	return false, nil
}

// exampleHelpers finds the test helpers earlier scaffolds wrote. It ignores the
// file about to be written, so retrying a failed scaffold gives the same output.
func (c cli) exampleHelpers(own string) (map[string]bool, error) {
	files, err := filepath.Glob(c.path("web/*_test.go"))
	if err != nil {
		return nil, err
	}
	helpers := map[string]bool{}
	for _, name := range files {
		if filepath.Base(name) == own {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && file.Name.Name == "web_test" {
				helpers[fn.Name.Name] = true
			}
		}
	}
	return helpers, nil
}
