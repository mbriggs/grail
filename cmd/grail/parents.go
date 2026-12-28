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
	"reflect"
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
	helpers, err := c.exampleHelpers(r.slug() + "_test.go")
	if err != nil {
		return err
	}
	r.HasExample = helpers[r.Example()]
	for i := range r.References {
		ref := &r.References[i]
		table := inflection.Plural(strings.TrimSuffix(ref.Column, "_id"))
		if table == r.Table && !ref.Nullable {
			return fmt.Errorf("%s cannot require a parent of its own kind, add a nullable %s in a migration", r.Table, ref.Column)
		}
		found, err := c.hasTable(table, migrations, cfg)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%s refers to %s, but no migration creates that table. Generate it first", ref.Column, table)
		}
		ref.Placeholder = !helpers[ref.Example] && table != r.Table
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

// checkNewTable also refuses a test helper that the new table's own test declares.
func (c cli) checkNewTable(r *resource, migrations string, cfg packages) error {
	if err := c.checkParents(r, migrations, cfg); err != nil {
		return err
	}
	if r.HasExample {
		return fmt.Errorf("a test under web already declares %s. Delete it, since this scaffold writes its own", r.Example())
	}
	return nil
}

// nameParent decides how a visitor recognizes the parent. Without a name, the form
// asks for its ID.
func (c cli) nameParent(r *resource, ref *resourceField, table, migrations string, cfg packages) error {
	i, err := cfg.owner(table)
	if err != nil {
		return err
	}
	columns, err := tableColumns(table, migrations)
	if err != nil {
		return err
	}
	// Migrations can hide a column from us, so look for credentials in both places.
	fields, err := c.recordColumns(cfg.Records[i].Output, ref.ParentModel())
	if err != nil {
		return err
	}
	ref.Choice = labelColumn(append(columns, fields...))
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
	if r.Associations != nil {
		return r.Associations[name] == name
	}
	return recordgen.QueryField(name) == name && !slices.ContainsFunc(r.Fields, func(f resourceField) bool {
		return f.Name == name || f.Query == name
	})
}

const secretName = `(?:\w*(?:password|secret|token|digest)\w*|\w+_key)` //nolint:gosec // It matches column names.

var secretColumn = regexp.MustCompile(`^` + secretName + `$`)

// accountColumn marks people who sign in without a password here.
var accountColumn = regexp.MustCompile(`^(?:provider|uid|admin|encrypted_\w+|passkey\w*)$`)

type column struct {
	name  string
	label bool // Required text, so every row has something to show.
}

// labelColumn picks the column that names a row. Rows with credentials belong to
// people, and a scaffold must not list every account to whoever opens the form.
func labelColumn(columns []column) string {
	if slices.ContainsFunc(columns, func(c column) bool { return secretColumn.MatchString(c.name) || accountColumn.MatchString(c.name) }) {
		return ""
	}
	for _, name := range []string{"name", "title"} {
		if slices.Contains(columns, column{name, true}) {
			return name
		}
	}
	return "" // Any other column may be long or private.
}

// recordColumns reads the column names of a generated record from its tags. A record
// that has not been generated has none.
func (c cli) recordColumns(output, model string) ([]column, error) {
	file, err := parser.ParseFile(token.NewFileSet(), c.path(output), nil, parser.SkipObjectResolution)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var columns []column
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.TypeSpec)
		if !ok || spec.Name.Name != model {
			return true
		}
		record, ok := spec.Type.(*ast.StructType)
		if !ok {
			return true
		}
		for _, field := range record.Fields.List {
			if field.Tag == nil {
				continue
			}
			tag := reflect.StructTag(strings.Trim(field.Tag.Value, "`"))
			columns = append(columns, column{name: strings.ToLower(tag.Get("db"))})
		}
		return false
	})
	return columns, nil
}

const tableName = `(?:"?\w+"?\.)?"?(\w+)"?`

var (
	quotedText   = regexp.MustCompile(`(?s)'[^']*'|--[^\n]*|/\*.*?\*/`)
	createTable  = regexp.MustCompile(`(?is)\bcreate\s+table\s+(if\s+not\s+exists\s+)?` + tableName + `\s*\((.*)`)
	dropTable    = regexp.MustCompile(`(?i)\bdrop\s+table\s+(?:if\s+exists\s+)?` + tableName)
	alterTable   = regexp.MustCompile(`(?is)\balter\s+table\s+(?:if\s+exists\s+)?(?:only\s+)?` + tableName + `\s(.*)`)
	tableColumn  = regexp.MustCompile(`(?m)(?:^|,)[ \t]*"?(\w+)"?[ \t]+([^,\n]*)`)
	requiredText = regexp.MustCompile(`(?i)^(?:text|varchar|character varying)\b.*\bnot null\b`)
	renameTable  = regexp.MustCompile(`(?i)\brename\s+to\s+` + tableName)
	addColumn    = regexp.MustCompile(`(?i)\badd\s+(?:column\s+)?(?:if\s+not\s+exists\s+)?"?(\w+)"?\s+([^,]*)`)
	renameColumn = regexp.MustCompile(`(?i)\brename\s+(?:column\s+)?"?(\w+)"?\s+to\s+"?(\w+)`)
	dropColumn   = regexp.MustCompile(`(?i)\bdrop\s+(?:column\s+)?(?:if\s+exists\s+)?"?(\w+)`)
	alterColumn  = regexp.MustCompile(`(?i)\balter\s+(?:column\s+)?"?(\w+)`)
)

// tables follows the columns of each table through the migrations.
type tables map[string][]column

// tableColumns replays the migrations, including any that have not run. It reads
// only the statements it needs and drops a label whenever it is unsure.
func tableColumns(table, migrations string) ([]column, error) {
	files, err := filepath.Glob(filepath.Join(migrations, "*.sql"))
	if err != nil {
		return nil, err
	}
	schema := tables{}
	for _, file := range files {
		src, err := os.ReadFile(file) //nolint:gosec // The application owns its migration directory.
		if err != nil {
			return nil, err
		}
		up, _, _ := strings.Cut(string(src), "---- create above / drop below ----")
		for statement := range strings.SplitSeq(quotedText.ReplaceAllString(up, "''"), ";") {
			schema.apply(statement)
		}
	}
	return schema[table], nil
}

func (t tables) apply(statement string) {
	if m := createTable.FindStringSubmatch(statement); m != nil {
		t.create(strings.ToLower(m[2]), m[3], m[1] != "")
	} else if m := dropTable.FindStringSubmatch(statement); m != nil {
		delete(t, strings.ToLower(m[1]))
	} else if m := alterTable.FindStringSubmatch(statement); m != nil {
		t.alter(strings.ToLower(m[1]), m[2])
	}
}

// create adds a table. A second one with IF NOT EXISTS changes nothing, and one in
// another schema leaves us unsure which is meant. Both still count for credentials.
func (t tables) create(name, body string, optional bool) {
	existing := t[name]
	if len(existing) > 0 && !optional {
		for i := range existing {
			existing[i].label = false
		}
	}
	for _, m := range tableColumn.FindAllStringSubmatch(body, -1) {
		label := len(existing) == 0 && requiredText.MatchString(m[2])
		t[name] = append(t[name], column{strings.ToLower(m[1]), label})
	}
}

func (t tables) alter(name, change string) {
	if to := renameTable.FindStringSubmatch(change); to != nil {
		t[strings.ToLower(to[1])] = t[name]
		delete(t, name)
		return
	}
	for _, m := range renameColumn.FindAllStringSubmatch(change, -1) {
		for i, c := range t[name] {
			if c.name == strings.ToLower(m[1]) {
				t[name][i].name = strings.ToLower(m[2])
			}
		}
	}
	for _, m := range dropColumn.FindAllStringSubmatch(change, -1) {
		t[name] = slices.DeleteFunc(t[name], func(c column) bool { return c.name == strings.ToLower(m[1]) })
	}
	for _, m := range alterColumn.FindAllStringSubmatch(change, -1) {
		for i, c := range t[name] {
			if c.name == strings.ToLower(m[1]) {
				t[name][i].label = false
			}
		}
	}
	for _, m := range addColumn.FindAllStringSubmatch(change, -1) {
		t[name] = append(t[name], column{strings.ToLower(m[1]), requiredText.MatchString(m[2])})
	}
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
	if !r.Forms() {
		return nil
	}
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
func (r resource) ModelLabel() string { return sentence(r.Scope) }

// ModelWords goes inside a sentence, as in Save line item.
func (r resource) ModelWords() string { return words(r.Scope) }

// Variable starts the names of the controller's variables, such as lineItem.
func (r resource) Variable() string {
	first, rest, _ := strings.Cut(r.Scope, "_")
	return first + recordgen.GoName(rest)
}

// Heading is the first field to list, or a parent's ID if there is no other.
func (r resource) Heading() resourceField {
	if f := r.Editable(); f != nil {
		if f.Optional {
			return resourceField{Name: "ID"} // A link needs some text.
		}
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
