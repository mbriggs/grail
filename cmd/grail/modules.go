package main

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const packagesPath = "grail.json"

// inModule gives a new table to the package in dir, and returns how grail.json changes.
// It starts the package if there's none. The edit is nil if grail.json already says so.
func (c cli) inModule(dir, table, migrations string) (packages, *sourceEdit, error) {
	before, err := os.ReadFile(c.path(packagesPath))
	if err != nil && !os.IsNotExist(err) {
		return packages{}, nil, err
	}
	src := before
	if before == nil {
		src = []byte("{\n  \"records\": [\n    {\"package\": \"domain\", \"output\": \"domain/records.gen.go\"}\n  ]\n}\n")
	}
	cfg, err := decodePackages(src)
	if err == nil {
		err = cfg.claim()
	}
	if err != nil {
		return cfg, nil, err
	}
	i := slices.IndexFunc(cfg.Records, func(r recordPackage) bool { return filepath.ToSlash(filepath.Dir(r.Output)) == dir })
	if owner, listed := cfg.owners[table]; listed {
		if owner == i && i >= 0 {
			return cfg, nil, nil
		}
		return cfg, nil, fmt.Errorf("%s already gives %s to another package or to sql_only. Change it there first", packagesPath, table)
	}
	if i >= 0 && cfg.Records[i].queriesOnly() {
		return cfg, nil, fmt.Errorf("%s owns no tables. Use another module, or list a table for it in %s", dir, packagesPath)
	}
	name, err := json.Marshal(table)
	if err != nil {
		return cfg, nil, err
	}
	after := src
	switch {
	case i < 0:
		pkg, moduleErr := c.newModule(dir)
		if moduleErr != nil {
			return cfg, nil, moduleErr
		}
		entry := fmt.Sprintf("\n    {\"package\": %q, \"output\": %q, \"associations\": true, \"tables\": [%s]}", pkg, dir+"/records.gen.go", name)
		after, err = appendJSON(src, "/records", entry)
	case cfg.Records[i].Tables != nil:
		after, err = appendJSON(src, jsontext.Pointer("/records/"+strconv.Itoa(i)+"/tables"), " "+string(name))
	}
	if err != nil {
		return cfg, nil, err
	}
	earlier := cfg
	if cfg, err = decodePackages(after); err != nil {
		return cfg, nil, err
	}
	if err = cfg.claim(); err != nil || bytes.Equal(src, after) {
		return cfg, nil, err
	}
	// An earlier owner has the table's records, and then the table exists.
	search := cfg
	if _, unowned := earlier.owner(table); unowned == nil {
		search = earlier
	}
	exists, err := c.hasTable(table, migrations, search)
	if err != nil {
		return cfg, nil, err
	}
	if exists {
		return cfg, nil, fmt.Errorf("there is a table %s already. To move it, list it for %s in %s, then move its code there", table, dir, packagesPath)
	}
	return cfg, &sourceEdit{path: packagesPath, before: before, after: after}, nil
}

// packagesFor reads grail.json, with a new table in the module if one is named.
func (c cli) packagesFor(module, table, migrations string) (packages, *sourceEdit, error) {
	if module == "" {
		cfg, err := c.readPackages()
		return cfg, nil, err
	}
	return c.inModule(module, table, migrations)
}

// newModule names the package that gets its first table. It refuses folders that
// hold something else in an application.
func (c cli) newModule(dir string) (string, error) {
	parts := strings.Split(dir, "/")
	for _, part := range parts {
		if !token.IsIdentifier(part) || part != strings.ToLower(part) || part[0] == '_' {
			return "", fmt.Errorf("--in takes the folder of a module, such as billing, not %q", dir)
		}
	}
	name, _, err := c.declaredNames(dir)
	if err != nil {
		return "", err
	}
	if name == "" {
		name = parts[len(parts)-1]
	}
	elsewhere := slices.Contains([]string{"bin", "cmd", "db", "web"}, parts[0]) || slices.Contains([]string{"internal/boot", "internal/testapp"}, dir)
	if elsewhere || slices.Contains(parts, "vendor") || slices.Contains(parts, "testdata") || name != "domain" && resourcePackage(name, "_") != name {
		return "", fmt.Errorf("%s isn't a place for a module. Use a folder of its own, such as billing", dir)
	}
	return name, nil
}

// appendJSON adds an element to an array, and leaves the rest of the document as it is.
func appendJSON(src []byte, array jsontext.Pointer, element string) ([]byte, error) {
	d := jsontext.NewDecoder(bytes.NewReader(src))
	for last := int64(0); ; last = d.InputOffset() {
		tok, err := d.ReadToken()
		if err != nil {
			return nil, fmt.Errorf("%s: no array at %s: %w", packagesPath, array, err)
		}
		if tok.Kind() != jsontext.KindEndArray || d.StackPointer() != array {
			continue
		}
		if src[last-1] == '[' {
			element = strings.TrimPrefix(element, " ")
		} else {
			element = "," + element
		}
		return slices.Insert(slices.Clone(src), int(last), []byte(element)...), nil
	}
}

// moduleArgs takes --in out of a generator's arguments.
func moduleArgs(generator string, args []string) (module string, rest []string, err error) {
	module, rest, err = cutFlag(args, "--in")
	if err != nil {
		return "", nil, errors.New("--in needs a module, such as --in billing")
	}
	for _, arg := range rest {
		if dir, name := path.Split(arg); dir != "" && name != "" && !strings.Contains(arg, ":") {
			return "", nil, fmt.Errorf("to put %s in a module, write grail generate %s --in %s %s", name, generator, strings.Trim(dir, "/"), name)
		}
	}
	return strings.TrimSuffix(module, "/"), rest, nil
}

// keepAliases leaves a module's alias in the new files where a file beside them already
// declares its name.
func (c cli) keepAliases(r *resource, files ...string) error {
	for _, file := range append(files, "web/routes_test.go") {
		dir, test := filepath.Dir(file), strings.HasSuffix(file, "_test.go")
		entries, err := os.ReadDir(c.path(dir))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() || path.Ext(entry.Name()) != ".go" || strings.HasSuffix(entry.Name(), "_test.go") != test {
				continue
			}
			src, err := readSource(c.path(dir), entry.Name())
			if err != nil {
				return err
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), entry.Name(), src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			if test && !strings.HasSuffix(parsed.Name.Name, "_test") {
				continue
			}
			for _, id := range packageNames(parsed) {
				maps.DeleteFunc(r.Modules, func(_, name string) bool { return name == id.Name })
			}
		}
	}
	return nil
}

// nameModules calls imported record packages by their own names. The templates say
// domain for the record's package, and parent1 for another. Those stay where the file
// already uses the name for something else.
func nameModules(src []byte, modules map[string]string) ([]byte, error) {
	if len(modules) == 0 {
		return src, nil
	}
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "", src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	refs, taken := map[string][]*ast.Ident{}, map[string]bool{}
	for _, imp := range file.Imports {
		if imp.Name != nil {
			refs[imp.Name.Name] = append(refs[imp.Name.Name], imp.Name)
		}
	}
	for _, decl := range file.Decls {
		ast.Inspect(decl, func(n ast.Node) bool { return collectNames(n, modules, refs, taken) })
	}
	names := freeNames(modules, refs, taken)
	type change struct {
		at, end int
		name    string
	}
	var changes []change
	offset := func(at token.Pos) int { return files.PositionFor(at, false).Offset }
	for alias, name := range names {
		for _, use := range refs[alias] {
			changes = append(changes, change{offset(use.Pos()), offset(use.End()), name})
		}
	}
	for _, imp := range file.Imports {
		from, _ := strconv.Unquote(imp.Path.Value)
		if imp.Name != nil && names[imp.Name.Name] == path.Base(from) {
			changes = slices.DeleteFunc(changes, func(c change) bool { return c.at == offset(imp.Name.Pos()) })
			changes = append(changes, change{offset(imp.Name.Pos()), offset(imp.Name.End()), ""})
		}
	}
	slices.SortFunc(changes, func(a, b change) int { return b.at - a.at })
	for _, c := range changes {
		src = slices.Replace(src, c.at, c.end, []byte(c.name)...)
	}
	return format.Source(src)
}

// collectNames tells uses of a module's package from names of anything else.
func collectNames(n ast.Node, modules map[string]string, refs map[string][]*ast.Ident, taken map[string]bool) bool {
	switch n := n.(type) {
	case *ast.ImportSpec:
		if n.Name == nil {
			from, _ := strconv.Unquote(n.Path.Value)
			taken[path.Base(from)] = true
		} else if modules[n.Name.Name] == "" {
			taken[n.Name.Name] = true
		}
		return false
	case *ast.SelectorExpr:
		if pkg, ok := n.X.(*ast.Ident); ok && modules[pkg.Name] != "" {
			refs[pkg.Name] = append(refs[pkg.Name], pkg)
		} else {
			ast.Inspect(n.X, func(n ast.Node) bool { return collectNames(n, modules, refs, taken) })
		}
		return false
	case *ast.StructType:
		for _, field := range n.Fields.List {
			ast.Inspect(field.Type, func(n ast.Node) bool { return collectNames(n, modules, refs, taken) })
		}
		return false
	case *ast.Ident:
		taken[n.Name] = true
	}
	return true
}

// freeNames drops each module whose name the file uses for something else.
func freeNames(modules map[string]string, refs map[string][]*ast.Ident, taken map[string]bool) map[string]string {
	names := map[string]string{}
	for alias, name := range modules {
		if len(refs[alias]) > 0 {
			names[alias] = name
		}
	}
	for {
		wanted := map[string]int{}
		for alias := range refs {
			if name, renamed := names[alias]; renamed {
				wanted[name]++
			} else {
				wanted[alias]++
			}
		}
		kept := len(names)
		for alias, name := range names {
			if name != alias && (taken[alias] || taken[name] || wanted[name] > 1) || types.Universe.Lookup(name) != nil {
				delete(names, alias)
			}
		}
		if len(names) == kept {
			return names
		}
	}
}
