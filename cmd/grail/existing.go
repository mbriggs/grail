package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jinzhu/inflection"
	"github.com/mbriggs/grail/internal/naming"
	"github.com/mbriggs/grail/recordgen"
)

// existingRecord is what a generated record says about its table. It comes from the
// source, so the application needs neither a database nor a build.
type existingRecord struct {
	model        string
	table        string
	columns      []recordColumn
	keys         []string
	associations map[string]string // Field to the record it holds.
	versioned    bool
	saves        bool
}

type recordColumn struct {
	name, field, typ string
	parentID         string // The type of the ID that it refers to, if it names a table.
	written          bool   // The application can write it.
	required         bool   // Nothing else fills it in for a new row.
	date, unique     bool
	partial          bool // Only some rows have to differ.
}

func (c recordColumn) nullable() bool { return strings.HasPrefix(c.typ, "*") }

func (r existingRecord) column(name string) *recordColumn {
	for i := range r.columns {
		if r.columns[i].name == name {
			return &r.columns[i]
		}
	}
	return nil
}

// idType is the type of an integer id that is the whole primary key.
func (r existingRecord) idType() string {
	id := r.column("id")
	if id == nil || !slices.Equal(r.keys, []string{"id"}) || id.typ != "int64" && id.typ != "int32" {
		return ""
	}
	return id.typ
}

func (c cli) readRecord(output, model string) (existingRecord, error) {
	found := existingRecord{model: model, associations: map[string]string{}}
	src, err := os.ReadFile(c.path(output))
	if errors.Is(err, fs.ErrNotExist) {
		return found, fmt.Errorf("%s hasn't been generated yet. Run grail db:prepare first", output)
	}
	if err != nil {
		return found, err
	}
	file, err := parser.ParseFile(token.NewFileSet(), output, src, parser.SkipObjectResolution)
	if err != nil {
		return found, err
	}
	definition := map[string]ast.Expr{}
	required := map[string]bool{}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil || !isNamed(d.Recv.List[0].Type, "ops"+model) {
				continue
			}
			found.saves = found.saves || d.Name.Name == "Save"
			if d.Name.Name == "writePlan" {
				required = requiredFields(d)
			}
		case *ast.GenDecl:
			found.readStruct(src, d)
			if fields := storeDefinition(d, "store"+model); fields != nil {
				definition = fields
			}
		}
	}
	if len(found.columns) == 0 {
		return found, fmt.Errorf("%s has no %s record. Check the name of the table, or run grail db:migrate if it's new", output, model)
	}
	if !found.saves {
		return found, fmt.Errorf("%s can only be read, for example because it's a view. These pages need a record that can be saved", model)
	}
	if name := definition["Name"]; name != nil {
		if lit, ok := name.(*ast.BasicLit); ok {
			found.table, _ = strconv.Unquote(lit.Value)
		}
	}
	found.describe(definition, required)
	return found, nil
}

func isNamed(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name
}

// describe applies what db:generate read from the database.
func (r *existingRecord) describe(definition map[string]ast.Expr, required map[string]bool) {
	r.keys = textList(definition["Keys"])
	r.versioned = isNamed(definition["Versioned"], "true")
	written, dates := textList(definition["Writable"]), textList(definition["Dates"])
	unique := singleColumns(definition["Indexes"])
	for i := range r.columns {
		c := &r.columns[i]
		c.written, c.date = slices.Contains(written, c.name), slices.Contains(dates, c.name)
		c.required = required[c.field]
		always, found := unique[c.name]
		c.unique, c.partial = found, found && !always
	}
}

func (r *existingRecord) readStruct(src []byte, decl *ast.GenDecl) {
	for _, spec := range decl.Specs {
		typ, ok := spec.(*ast.TypeSpec)
		if !ok || typ.Name.Name != r.model {
			continue
		}
		record, ok := typ.Type.(*ast.StructType)
		if !ok {
			continue
		}
		for _, field := range record.Fields.List {
			if field.Tag == nil || len(field.Names) != 1 {
				continue
			}
			name, kind := field.Names[0].Name, string(src[field.Type.Pos()-1:field.Type.End()-1])
			switch db := reflect.StructTag(strings.Trim(field.Tag.Value, "`")).Get("db"); db {
			case "":
			case "-":
				if parent, one := strings.CutPrefix(kind, "*"); one {
					r.associations[name] = parent
				}
			default:
				r.columns = append(r.columns, recordColumn{name: db, field: name, typ: kind})
			}
		}
	}
}

// storeDefinition returns the fields of the record.Definition in a store variable.
func storeDefinition(decl *ast.GenDecl, name string) map[string]ast.Expr {
	for _, spec := range decl.Specs {
		value, ok := spec.(*ast.ValueSpec)
		if !ok || len(value.Names) != 1 || value.Names[0].Name != name || len(value.Values) != 1 {
			continue
		}
		if call, ok := value.Values[0].(*ast.CallExpr); ok && len(call.Args) == 1 {
			return literalFields(call.Args[0])
		}
	}
	return nil
}

func literalFields(expr ast.Expr) map[string]ast.Expr {
	fields := map[string]ast.Expr{}
	if lit, ok := expr.(*ast.CompositeLit); ok {
		for _, elt := range lit.Elts {
			if pair, ok := elt.(*ast.KeyValueExpr); ok {
				if key, ok := pair.Key.(*ast.Ident); ok {
					fields[key.Name] = pair.Value
				}
			}
		}
	}
	return fields
}

func textList(expr ast.Expr) []string {
	var list []string
	if lit, ok := expr.(*ast.CompositeLit); ok {
		for _, elt := range lit.Elts {
			if text, ok := elt.(*ast.BasicLit); ok {
				if value, err := strconv.Unquote(text.Value); err == nil {
					list = append(list, value)
				}
			}
		}
	}
	return list
}

// singleColumns finds the columns that are unique without help from another, and
// whether that holds for every row.
func singleColumns(indexes ast.Expr) map[string]bool {
	names := map[string]bool{}
	if lit, ok := indexes.(*ast.CompositeLit); ok {
		for _, index := range lit.Elts {
			fields := literalFields(index)
			if columns := textList(fields["Columns"]); len(columns) == 1 {
				target, _ := fields["TargetSQL"].(*ast.BasicLit)
				names[columns[0]] = names[columns[0]] || target == nil || !strings.Contains(target.Value, ") WHERE ")
			}
		}
	}
	return names
}

// requiredFields finds the fields that Save always sends for a new row, because the
// database has no value of its own for them.
func requiredFields(plan *ast.FuncDecl) map[string]bool {
	fields := map[string]bool{}
	ast.Inspect(plan, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 5 || !isNamed(call.Args[4], "insert") {
			return true
		}
		if value, ok := call.Args[3].(*ast.SelectorExpr); ok {
			fields[value.Sel.Name] = true
		}
		return true
	})
	return fields
}

// findParents marks the columns that hold another table's ID.
func (c cli) findParents(record *existingRecord, cfg packages) error {
	for i := range record.columns {
		column := &record.columns[i]
		scope, named := strings.CutSuffix(column.name, "_id")
		if !named || scope == "" {
			continue
		}
		at, err := cfg.owner(inflection.Plural(scope))
		if err != nil {
			continue //nolint:nilerr // A table without records can't be a parent here.
		}
		output := cfg.Records[at].Output
		columns, err := c.recordColumns(output, recordgen.GoName(scope))
		if err != nil {
			return err
		}
		if len(columns) == 0 {
			continue
		}
		parent, err := c.readRecord(output, recordgen.GoName(scope))
		if column.parentID = parent.idType(); err != nil || column.parentID == "" {
			column.parentID = "other" // control explains why this can't be edited.
		}
	}
	return nil
}

// control names the scaffold's kind of field, or says why a form can't have one.
func (r existingRecord) control(c recordColumn) (kind, why string) {
	parent := ""
	if scope, ok := strings.CutSuffix(c.name, "_id"); ok {
		parent = recordgen.GoName(scope)
	}
	other := r.associations[parent]
	switch {
	case !c.written:
		return "", "the database fills it in"
	case c.field == "Save" || c.field == "Validate":
		return "", "the form's input has a method with that name"
	case other != "" && (other != parent || c.parentID == ""):
		return "", "it refers to a " + other + ", which a form can't find from that name"
	case c.parentID != "" && strings.TrimPrefix(c.typ, "*") != c.parentID:
		return "", "a form can only check a reference to an integer id of the same size"
	case c.parentID != "":
		return "references", ""
	}
	if kind := controlKinds[strings.TrimPrefix(c.typ, "*")]; kind != "" {
		if kind == "timestamp" && c.date {
			kind = "date"
		}
		return kind, ""
	}
	return "", "a form has no control for " + c.unsupported()
}

// unsupported names a type that generated pages can't handle.
func (c recordColumn) unsupported() string {
	if strings.TrimPrefix(c.typ, "*") == "any" {
		return "this column, because SQLite can keep any type in it. Declare it as TEXT for an exact decimal, or REAL for an approximate one"
	}
	return c.typ
}

// display names the kind of a column that a page only shows.
func (r existingRecord) display(c recordColumn) (kind, why string) {
	kind = controlKinds[strings.TrimPrefix(c.typ, "*")]
	if kind == "" {
		return "", "a generated page can't show " + c.unsupported()
	}
	if editable, _ := r.control(c); editable != "" {
		kind = editable
	}
	if kind == "timestamp" && c.date {
		kind = "date"
	}
	return kind, ""
}

var controlKinds = map[string]string{
	"string": "string", "int": "integer", "int16": "integer", "int32": "integer", "int64": "integer",
	"float64": "float", "bool": "boolean", "time.Time": "timestamp", "pgtype.UUID": "uuid", "pgtype.Numeric": "decimal",
}

// Changing one of these can forge a credential, a count, a decision or someone's
// access. It is only a guess from the name, so it shapes a suggestion and decides nothing.
var guardedColumn = regexp.MustCompile(`credential|passkey|salt|encrypted|otp|auth|admin|role|scope|provider|epoch|sign_in|_hash$|_type$|_version$|(^|_)uid$|_count(?:er)?$|(?:deleted|verified|confirmed|approved|deactivated|revoked|consumed)_at$`)

// guarded says why a column stays out of the suggestion.
func (c recordColumn) guarded() string {
	switch {
	case secretColumn.MatchString(c.name) || guardedColumn.MatchString(c.name):
		return "it looks like a credential, a count or someone's access"
	case strings.HasSuffix(c.name, "_id"):
		return "it says who or what the row belongs to"
	}
	return ""
}

// suggest refuses to choose what a form can change. A column's name can't say whether
// a visitor may set it, so print a command to trim.
func (r existingRecord) suggest(name, table, parent string, pages resource) error {
	command := "bin/grail g controller " + name + " --from " + table
	if parent != "" {
		command += " --under " + parent
		parent = parentColumn(parent)
	}
	if pages.Shared != nil && !pages.Shared.NewPackage {
		command += " --base " + strings.TrimSuffix(pages.Shared.Base, "Controller")
	}
	if len(pages.Without) > 0 {
		command += " --only " + strings.Join(pages.kept(), ",")
	}
	var kept []string
	offered := false
	for _, column := range r.columns {
		if slices.Contains([]string{"id", "lock_version", "created_at", "updated_at", parent}, column.name) {
			continue
		}
		_, why := pages.fieldKind(r, column)
		if why == "" {
			why = column.guarded()
		}
		if why == "" {
			command, offered = command+" "+column.name, true
		} else {
			kept = append(kept, "  "+column.name+": "+why)
		}
	}
	if !offered {
		command += " COLUMN"
	}
	message := "name the columns that visitors can change, such as\n\n  " + command
	if !pages.Forms() {
		message = "name the columns to show, such as\n\n  " + command
	}
	if len(kept) > 0 {
		message += "\n\nThat leaves out\n" + strings.Join(kept, "\n")
	}
	return errors.New(message + "\n\nCheck the rest. A name can hide what a column controls")
}

func parentColumn(parent string) string { return inflection.Singular(naming.Snake(parent)) + "_id" }
