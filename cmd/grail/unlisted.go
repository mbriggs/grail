package main

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/mbriggs/grail/internal/queryfiles"
)

// checkUnlisted finds named queries in a folder that grail.json doesn't mention. They
// would be left out without a word.
func (c cli) checkUnlisted(cfg packages) error {
	listed := map[string]bool{}
	for _, r := range cfg.Records {
		listed[path.Dir(filepath.ToSlash(r.Output))] = true
	}
	var missing []string
	tree := os.DirFS(c.path("."))
	err := fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name == "." {
				return nil
			}
			// Another module generates its own code.
			_, modErr := fs.Stat(tree, name+"/go.mod")
			_, appErr := fs.Stat(tree, name+"/grail.json")
			if modErr == nil || appErr == nil || ignoredDir(entry.Name()) || entry.Name()[0] == '_' {
				return fs.SkipDir
			}
			return nil
		}
		dir := path.Dir(name)
		// A migration can end in .queries.sql too, and starts with its version.
		if !queryfiles.Is(entry.Name()) || listed[dir] || entry.Name()[0] <= '9' {
			return nil
		}
		src, err := fs.ReadFile(tree, name)
		if err != nil || len(bytes.TrimSpace(src)) == 0 {
			return err
		}
		listed[dir] = true
		missing = append(missing, c.unlistedEntry(name, dir))
		return nil
	})
	if err != nil || len(missing) == 0 {
		return err
	}
	where := "Add to records in grail.json"
	if _, err := os.Stat(c.path(packagesPath)); os.IsNotExist(err) {
		where = "Create grail.json with these records"
		missing = append([]string{`  {"package": "domain", "output": "domain/records.gen.go"}`}, missing...)
	}
	return fmt.Errorf("grail.json doesn't list a folder that has queries, so nothing was generated. %s, or rename a file that isn't for Grail:\n%s", where, strings.Join(missing, "\n"))
}

func (c cli) unlistedEntry(file, dir string) string {
	if dir == "." || dir == "web" {
		return "  " + file + " has to move, because generated code can't go in that folder"
	}
	pkg := strings.ToLower(path.Base(dir))
	sources, _ := filepath.Glob(filepath.Join(c.path(dir), "*.go"))
	for _, source := range sources {
		if parsed, err := parser.ParseFile(token.NewFileSet(), source, nil, parser.PackageClauseOnly); err == nil && !strings.HasSuffix(source, "_test.go") {
			pkg = parsed.Name.Name
			break
		}
	}
	if !token.IsIdentifier(pkg) {
		pkg = "PACKAGE"
	}
	return fmt.Sprintf("  {\"package\": %q, \"output\": %q, \"tables\": []}   for %s", pkg, path.Join(dir, "queries.gen.go"), file)
}
