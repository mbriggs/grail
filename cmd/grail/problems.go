package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jinzhu/inflection"

	"github.com/mbriggs/grail/recordgen"
)

// suggest names what somebody may have meant, or lists everything they can use.
func suggest(name string, names []string) string {
	best, least := "", 3
	for _, other := range names {
		if d := editDistance(name, other); d < least {
			best, least = other, d
		}
	}
	if best != "" {
		return "Did you mean " + best + "?"
	}
	return "Use " + strings.Join(names, ", ") + "."
}

func unknownCommand(name string) error {
	var names []string
	for line := range strings.Lines(usage) {
		if words := strings.Fields(line); len(words) > 1 && words[0] == "grail" {
			names = append(names, strings.Split(words[1], "|")...)
		}
	}
	hint := suggest(name, names)
	if !strings.HasPrefix(hint, "Did") {
		return fmt.Errorf("unknown command %q\n%s", name, usage)
	}
	return fmt.Errorf("unknown command %q. %s Run grail help for the list", name, hint)
}

// parseFlags keeps the flag package from printing a mistake that main prints too.
func parseFlags(flags *flag.FlagSet, args []string) error {
	var said bytes.Buffer
	flags.SetOutput(&said)
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(os.Stderr, said.String())
	}
	if err != nil {
		return flagError{strings.TrimSpace(said.String()), err}
	}
	return nil
}

type flagError struct {
	text string // The mistake and the flags that there are.
	err  error
}

func (e flagError) Error() string { return e.text }
func (e flagError) Unwrap() error { return e.err }

var errExists = errors.New("refusing to overwrite")

// refuseExisting stops before a generator replaces somebody's file.
func refuseExisting(root *os.Root, files []string) error {
	for _, file := range slices.Sorted(slices.Values(files)) {
		if _, err := root.Lstat(file); err == nil {
			return fmt.Errorf("%w %s. Nothing was written", errExists, file)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// fieldProblem says why a new table or column can't have this field.
func (d ddl) fieldProblem(field, col, typ string, repeated, create bool) error {
	_, kind, _ := strings.Cut(field, ":")
	kind, _, _ = strings.Cut(kind, ":")
	switch {
	case typ == "":
		types := slices.Sorted(maps.Keys(d.types))
		return fmt.Errorf("%s: no column has the type %s. %s", field, kind, suggest(kind, append(types, "references")))
	case !identifier.MatchString(col):
		return fmt.Errorf("%s: %q can't be a column's name. Use lowercase letters, digits and underscores", field, col)
	case create && (col == "id" || col == "created_at" || col == "updated_at"):
		return fmt.Errorf("%s: every new table has id, created_at and updated_at, so leave it out", field)
	case repeated:
		return fmt.Errorf("%s: the column %s is there twice", field, col)
	}
	return nil
}

var scaffoldTypes = []string{"string", "text", "integer", "bigint", "float", "decimal", "uuid", "date", "datetime", "timestamp", "boolean", "references"}

// scaffoldProblem checks the name and the fields that somebody typed.
func scaffoldProblem(scope, table string, fields []string) error {
	if !identifier.MatchString(scope) || scope[0] == '_' || strings.HasPrefix(table, "join_table_") {
		return fmt.Errorf("%q can't be a record's name. Use letters and digits, such as BlogPost", scope)
	}
	if one := inflection.Singular(table); one != scope {
		return fmt.Errorf("name one record, such as %s, and not the table", recordgen.GoName(one))
	}
	if len(fields) == 0 {
		return fmt.Errorf("%s needs at least one field, such as title:string", recordgen.GoName(scope))
	}
	for _, field := range fields {
		if _, kind, _, err := splitColumn(field); err != nil {
			return err
		} else if !slices.Contains(scaffoldTypes, kind) {
			return fmt.Errorf("%s: a scaffold has no form field for the type %s. %s", field, kind, suggest(kind, scaffoldTypes))
		}
	}
	return nil
}

// ungenerated explains a failed go mod tidy when the application's own records are
// missing. Go looks for their package on the internet then.
func (c cli) ungenerated(module, stderr string) string {
	cfg, err := c.loadPackages()
	if err != nil {
		return ""
	}
	for _, records := range cfg.Records {
		_, statErr := os.Stat(c.path(records.Output))
		if errors.Is(statErr, fs.ErrNotExist) && strings.Contains(stderr, module+"/"+filepath.ToSlash(filepath.Dir(records.Output))+": ") {
			return records.Output + " hasn't been generated yet. Run grail db:prepare, then try again.\n\n"
		}
	}
	return ""
}

// fieldHint shows how a form can edit the columns that a migration adds. It changes no
// files, since a column often isn't for visitors to fill in.
func (c cli) fieldHint(name string, fields []string, sqlite bool) string {
	match := alter.FindStringSubmatch(name)
	if match == nil || !strings.HasPrefix(name, "add_") {
		return ""
	}
	cfg, err := c.readPackages()
	if err != nil {
		return ""
	}
	at, err := cfg.owner(match[2])
	if err != nil {
		return ""
	}
	model := recordgen.GoName(inflection.Singular(match[2]))
	input := filepath.ToSlash(filepath.Join(filepath.Dir(cfg.Records[at].Output), resourcePackage(model, "input"), "input.go"))
	src, err := readSource(c.path("."), input)
	if err != nil {
		return ""
	}
	hint := columnHint{table: match[2], input: input, taken: inputNames(src), SQLite: sqlite}
	if hint.taken == nil {
		return ""
	}
	for _, field := range fields {
		if err := hint.add(field, cfg); err != nil {
			return ""
		}
	}
	return hint.String()
}

// inputNames lists the fields, methods and imports of a resource's input, or nothing if it
// no longer looks like the generated one.
func inputNames(src []byte) map[string]bool {
	file, err := parser.ParseFile(token.NewFileSet(), "input.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	names := map[string]bool{}
	for _, imported := range file.Imports {
		if imported.Name == nil {
			names[imported.Path.Value] = true
		}
	}
	var found bool
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			if n.Recv != nil {
				names[n.Name.Name] = true
			}
			return false
		case *ast.TypeSpec:
			fields, ok := n.Type.(*ast.StructType)
			if !ok || n.Name.Name != "Input" {
				return false
			}
			found = true
			for _, field := range fields.Fields.List {
				for _, id := range field.Names {
					names[id.Name] = true
				}
			}
			return false
		}
		return true
	})
	if !found || !names["apply"] {
		return nil
	}
	return names
}

type columnHint struct {
	table, input                 string
	taken                        map[string]bool
	SQLite, dated                bool
	first, members, lines, notes []string
}

func (h *columnHint) add(field string, cfg packages) error {
	col, kind, index, err := splitColumn(field)
	if err != nil {
		return err
	}
	if kind == "references" {
		h.first = append(h.first, "If "+h.table+" has rows already, leave out NOT NULL for "+col+" until each has a value.")
		h.notes = append(h.notes, "If people choose "+col+", the forms guide shows how to offer choices. If the application decides it, keep it out of the form.")
		return nil
	}
	goName := recordgen.GoName(col)
	if (recordColumn{name: col}).guarded() != "" || lockVersion(field) || h.taken[goName] || !slices.Contains(scaffoldTypes, kind) {
		return nil
	}
	if index == "uniq" || kind == "decimal" || kind == "uuid" {
		h.notes = append(h.notes, "A form that edits "+col+" also has to refuse a value that's wrong or taken. The validation guide shows how.")
		return nil
	}
	r := resource{SQLite: h.SQLite}
	if err := r.addField(resourceField{Column: col, Name: goName, Label: sentence(col)}, kind, field, cfg); err != nil {
		return err
	}
	f := r.Fields[0]
	h.dated = h.dated || r.Dates
	goType, control := "*"+f.Type, ""
	if kind == "boolean" {
		// A column that may be NULL has a third answer, which a checkbox can't show.
		goType = f.Type
		h.first = append(h.first, "Add NOT NULL DEFAULT false to "+col+", so that a form can show a checkbox.")
	}
	if f.Control != "" {
		control = fmt.Sprintf(" control:%q", f.Control)
	}
	h.members = append(h.members, fmt.Sprintf("    %s %s `form:%q label:%q%s`", f.Name, goType, col, f.Label, control))
	h.lines = append(h.lines, fmt.Sprintf("    row.%s = in.%s", f.Name, f.Name))
	return nil
}

func (h *columnHint) String() string {
	var parts []string
	if len(h.first) > 0 {
		parts = append(parts, "Before you run the migration:\n  "+strings.Join(h.first, "\n  "))
	}
	if len(h.members) > 0 {
		added := ""
		if h.dated && !h.taken[`"time"`] {
			added = " Import \"time\" there."
		}
		parts = append(parts,
			"Should people fill this in? After grail db:migrate, change "+h.input+"."+added,
			"  Add to Input:\n"+strings.Join(h.members, "\n"),
			"  Add to apply, before it returns row:\n"+strings.Join(h.lines, "\n"),
			"Forms that use Rows show the field by themselves.")
	}
	return strings.Join(append(parts, h.notes...), "\n\n")
}
