package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
		if err := c.nameParent(r, ref, table, migrations, cfg); err != nil {
			return err
		}
	}
	for i := range r.Fields {
		for _, ref := range r.References {
			if r.Fields[i].Column == ref.Column {
				r.Fields[i] = ref
			}
		}
	}
	return nil
}

// nameParent decides how a visitor recognizes the parent. Without a name, the form
// asks for its ID.
func (c cli) nameParent(r *resource, ref *resourceField, table, migrations string, cfg packages) error {
	columns, err := c.textColumns(table, migrations)
	if err != nil {
		return err
	}
	i, err := cfg.owner(table)
	if err != nil {
		return err
	}
	// Generated records know what every migration left behind.
	fields, ok, err := c.textFields(cfg.Records[i].Output, ref.ParentModel())
	if err != nil {
		return err
	}
	if ok {
		columns = append(slices.DeleteFunc(columns, func(name string) bool { return !secretColumn.MatchString(name) }), fields...)
	}
	ref.Choice = labelColumn(columns)
	if ref.Choice == "" {
		return nil
	}
	ref.Label = strings.TrimSuffix(ref.Label, " ID")
	target := cfg.Records[i]
	name := ref.ParentModel()
	if target.Associations != nil && *target.Associations && target.Package == r.Package && r.freeAssociation(name) {
		ref.Association = name
	}
	return nil
}

// freeAssociation reports whether db:generate will use this name unchanged.
func (r *resource) freeAssociation(name string) bool {
	return recordgen.QueryField(name) == name && !slices.ContainsFunc(r.Fields, func(f resourceField) bool {
		return f.Name == name || f.Query == name
	})
}

const secretName = `(?:\w*(?:password|secret|token|digest)\w*|\w+_key)` //nolint:gosec // It matches column names.

var secretColumn = regexp.MustCompile(`^` + secretName + `$`)

// labelColumn picks the column that names a row. Rows with credentials belong to
// people, and a scaffold must not list every account to whoever opens the form.
func labelColumn(columns []string) string {
	if slices.ContainsFunc(columns, secretColumn.MatchString) {
		return ""
	}
	for _, name := range []string{"name", "title"} {
		if slices.Contains(columns, name) {
			return name
		}
	}
	return "" // Any other column may be long or private.
}

// textFields reads the string fields of a generated record, in lower case. It
// reports false if the record has not been generated.
func (c cli) textFields(output, model string) (names []string, found bool, err error) {
	file, err := parser.ParseFile(token.NewFileSet(), c.path(output), nil, parser.SkipObjectResolution)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.TypeSpec)
		if !ok || spec.Name.Name != model {
			return true
		}
		record, ok := spec.Type.(*ast.StructType)
		if !ok {
			return true
		}
		found = true
		for _, field := range record.Fields.List {
			if kind, ok := field.Type.(*ast.Ident); !ok || kind.Name != "string" {
				continue
			}
			for _, name := range field.Names {
				names = append(names, strings.ToLower(name.Name))
			}
		}
		return false
	})
	return names, found, nil
}

var (
	quotedText  = regexp.MustCompile(`'[^']*'|--[^\n]*`)
	textColumn  = regexp.MustCompile(`(?im)(?:^|,)\s*"?(\w+)"?\s+(?:text|varchar|character varying)\b[^,\n]*\bnot null\b`)
	secretLine  = regexp.MustCompile(`(?im)(?:^|,)\s*"?(` + secretName + `)"?\s`)
	addedColumn = regexp.MustCompile(`(?i)\badd\s+(?:column\s+)?(?:if\s+not\s+exists\s+)?"?(` + secretName + `)\b`)
	reshaped    = regexp.MustCompile(`(?i)\b(?:rename|drop|alter)\b`)
)

// textColumns reads the required text columns of a table from its migration, for a
// parent that has not been generated yet. It adds any column that holds a
// credential, whether or not it is required or was there from the start. A later
// migration that reshapes the table leaves only those.
func (c cli) textColumns(table, migrations string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(migrations, "*.sql"))
	if err != nil {
		return nil, err
	}
	name := `(?:"?\w+"?\.)?"?` + regexp.QuoteMeta(table) + `"?`
	created := regexp.MustCompile(`(?i)\bcreate\s+table\s+(?:if\s+not\s+exists\s+)?` + name + `\s*\(([^;]*)`)
	altered := regexp.MustCompile(`(?i)\balter\s+table\s+(?:only\s+)?` + name + `\s([^;]*)`)
	renamed := regexp.MustCompile(`(?i)\brename\s+to\s+` + name + `\s*;`)
	var columns []string
	for _, file := range files {
		src, err := os.ReadFile(file) //nolint:gosec // The application owns its migration directory.
		if err != nil {
			return nil, err
		}
		up, _, _ := strings.Cut(string(src), "---- create above / drop below ----")
		up = quotedText.ReplaceAllString(up, "''")
		for _, body := range created.FindAllStringSubmatch(up, -1) {
			columns = append(columns, matches(textColumn, body[1])...)
			columns = append(columns, matches(secretLine, body[1])...)
		}
		stale := renamed.MatchString(up)
		for _, change := range altered.FindAllStringSubmatch(up, -1) {
			columns = append(columns, matches(addedColumn, change[1])...)
			stale = stale || reshaped.MatchString(change[1])
		}
		if stale {
			columns = slices.DeleteFunc(columns, func(name string) bool { return !secretColumn.MatchString(name) })
		}
	}
	return columns, nil
}

func matches(pattern *regexp.Regexp, src string) []string {
	var names []string
	for _, match := range pattern.FindAllStringSubmatch(src, -1) {
		names = append(names, strings.ToLower(match[1]))
	}
	return names
}

func (f resourceField) parentScope() string { return strings.TrimSuffix(f.Column, "_id") }

func (f resourceField) ParentModel() string { return recordgen.GoName(f.parentScope()) }

// ParentType names the parent's record as the controller imports it.
func (f resourceField) ParentType() string {
	pkg, _, _ := strings.Cut(f.Parent, ".")
	return pkg + "." + f.ParentModel()
}

// ParentRows names the parents in a local variable, such as categories.
func (f resourceField) ParentRows() string {
	name := recordgen.GoName(inflection.Plural(f.parentScope()))
	return strings.ToLower(name[:1]) + name[1:]
}

func (f resourceField) ChoiceName() string  { return recordgen.GoName(f.Choice) }
func (f resourceField) ChoiceQuery() string { return recordgen.QueryField(f.Choice) }

// Choices lists the parents that a visitor picks by name.
func (r resource) Choices() []resourceField {
	return slices.DeleteFunc(slices.Clone(r.FormReferences()), func(f resourceField) bool { return f.Choice == "" })
}

// Shown lists the parents that Show loads with the record.
func (r resource) Shown() []resourceField {
	return slices.DeleteFunc(slices.Clone(r.FormReferences()), func(f resourceField) bool { return f.Association == "" })
}

// NeedsDB reports whether even an empty form reads the database.
func (r resource) NeedsDB() bool { return r.Under != nil || len(r.Choices()) > 0 }

// ControllerImports are the other record packages that the controller names.
func (r resource) ControllerImports() map[string]string {
	refs := r.Choices()
	if r.Under != nil {
		refs = append(refs, *r.Under)
	}
	used := map[string]string{}
	for _, ref := range refs {
		alias, _, _ := strings.Cut(ref.Parent, ".")
		if dir := r.Parents[alias]; dir != "" {
			used[alias] = dir
		}
	}
	return used
}

// ModelLabel reads like the start of a sentence, such as Line item.
func (r resource) ModelLabel() string {
	return strings.ToUpper(r.Scope[:1]) + strings.ReplaceAll(r.Scope[1:], "_", " ")
}

// Heading is the first field to list, or a parent's ID if there is no other.
func (r resource) Heading() resourceField {
	if f := r.Editable(); f != nil {
		return *f
	}
	return r.Fields[0]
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
