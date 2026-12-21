package recordgen_test

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
)

// Resolve dependency exports once per worker. Only import the packages the
// generated files use, without loading all of their transitive source files.
type graphImports struct{ types.Importer }

func loadGraphTypes(t testing.TB) graphImports {
	t.Helper()
	const format = "{{if .Export}}{{.ImportPath}}\t{{.Export}}{{end}}"
	cmd := testcases.GoCommand(t.Context(), "list", "-deps", "-export", "-f", format,
		"github.com/mbriggs/grail/record/pg", "github.com/mbriggs/grail/record/sqlite")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for line := range strings.Lines(string(out)) {
		name, path, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if !ok || !filepath.IsAbs(path) {
			t.Fatalf("invalid export path: %q", line)
		}
		files[name] = path
	}
	return graphImports{importer.ForCompiler(token.NewFileSet(), "gc", func(name string) (io.ReadCloser, error) {
		path, ok := files[name]
		if !ok {
			return nil, fmt.Errorf("missing export data for %q", name)
		}
		// Resolve only the archive Go listed for this import.
		return os.OpenInRoot(filepath.Dir(path), filepath.Base(path))
	})}
}

var graphNames = [...]string{"warehouse", "pallet", "crate", "parcel"}

// Each byte selects optional columns and constraints on one table. A
// foreign key can only reference an earlier table, which always has an ID.
func modelGraph(target recordgen.Target, codes []byte) []schema.Table {
	n := max(1, min(len(codes), len(graphNames)))
	tables := make([]schema.Table, n)
	for i := range n {
		var code byte
		if i < len(codes) {
			code = codes[i]
		}
		table := graphTable(target, i, code)
		if i > 0 && code&32 != 0 {
			parent := int(code) % i
			key := graphNames[parent] + "_id"
			column := tables[parent].Columns[0]
			column.Name = key
			column.Nullable = code&2 != 0
			table.Columns = append(table.Columns, column)
			table.ForeignKeys = []schema.ForeignKey{{Name: table.Name + "_" + key, Columns: []string{key}, ReferencedTable: tables[parent].Name, ReferencedColumns: []string{"id"}, Validated: true}}
		}
		tables[i] = table
	}
	return tables
}

func graphTable(target recordgen.Target, index int, code byte) schema.Table {
	column := func(name, pg, lite string) schema.Column {
		if target == recordgen.SQLite {
			return schema.Column{Name: name, Type: lite, SQLType: lite}
		}
		return schema.Column{Name: name, TypeSchema: "pg_catalog", Type: pg, SQLType: pg}
	}
	table := schema.Table{Engine: schema.Engine(target), Name: graphNames[index] + "s", PrimaryKey: []string{"id"}, Columns: []schema.Column{column("id", "int8", "INTEGER")}}
	if code&1 != 0 {
		label := column("label", "text", "TEXT")
		label.Nullable = code&2 != 0
		if code&8 != 0 {
			label.Default = "'ready'"
		}
		table.Columns = append(table.Columns, label)
		if code&4 != 0 {
			table.Indexes = []schema.Index{{Name: table.Name + "_label", Valid: true, Unique: true, Columns: []string{"label"}, ConflictTarget: "(label)"}}
		}
	}
	if code&16 != 0 {
		state := column("state", "phase", "TEXT")
		if target == recordgen.PostgreSQL {
			state.TypeSchema = "public"
			state.EnumValues = []string{"pending", "in transit", "done"}
		}
		state.Nullable = code&2 != 0
		table.Columns = append(table.Columns, state)
	}
	if code&64 != 0 {
		at := column("arrived_at", "timestamptz", "DATETIME(6)")
		at.Nullable = code&2 != 0
		table.Columns = append(table.Columns, at)
	}
	if code&128 != 0 {
		count := column("units", "int4", "INTEGER")
		count.Default = "3"
		table.Columns = append(table.Columns, count)
	}
	return table
}

func (deps graphImports) check(t *testing.T, flags byte, codes []byte) []byte {
	t.Helper()
	target := recordgen.PostgreSQL
	if flags&1 != 0 {
		target = recordgen.SQLite
	}
	opts := recordgen.Options{Associations: flags&2 != 0}
	tables := modelGraph(target, codes)
	generate := func() []byte {
		t.Helper()
		src, err := target.Generate("inventory", modelGraph(target, codes), opts)
		if err != nil {
			t.Fatalf("generate %s associations=%t graph=%x: %v", target, opts.Associations, codes, err)
		}
		return src
	}
	src := generate()
	if !bytes.Equal(src, generate()) {
		t.Fatalf("nondeterministic %s graph %x", target, codes)
	}
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "records.gen.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	cfg := types.Config{Importer: deps}
	pkg, err := cfg.Check("inventory", files, []*ast.File{file}, nil)
	if err != nil {
		t.Fatalf("%s associations=%t graph=%x: %v", target, opts.Associations, codes, err)
	}
	// Valid but empty source would otherwise satisfy the type checker.
	for i, table := range tables {
		name := recordgen.GoName(graphNames[i])
		model := pkg.Scope().Lookup(name)
		if model == nil {
			t.Fatalf("missing model %s", name)
		}
		for _, col := range table.Columns {
			field, _, _ := types.LookupFieldOrMethod(model.Type(), false, pkg, recordgen.GoName(col.Name))
			v, ok := field.(*types.Var)
			if !ok || !v.IsField() {
				t.Fatalf("missing field %s.%s", name, col.Name)
			}
			_, pointer := v.Type().(*types.Pointer)
			if col.Nullable != pointer {
				t.Fatalf("field %s.%s has type %s, nullable=%t", name, col.Name, v.Type(), col.Nullable)
			}
		}
	}
	return src
}

func FuzzModelGraphs(f *testing.F) {
	deps := loadGraphTypes(f)
	f.Add(byte(0), []byte{})
	f.Add(byte(1), []byte{0})
	f.Add(byte(2), []byte{255, 255, 255})
	f.Add(byte(3), []byte{7, 123, 35, 191})
	f.Fuzz(func(t *testing.T, flags byte, codes []byte) {
		deps.check(t, flags, codes[:min(len(codes), len(graphNames))])
	})
}

func TestModelGraphs(t *testing.T) {
	deps := loadGraphTypes(t)
	for flags := range byte(4) {
		for _, codes := range [][]byte{nil, {255, 255, 255, 255}} {
			src := deps.check(t, flags, codes)
			dir := t.TempDir()
			writeModelFile(t, dir, "records.gen.go", src)
			cmd := testcases.GoCommand(t.Context(), "vet", filepath.Join(dir, "records.gen.go"))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("go vet flags=%d codes=%x: %v\n%s", flags, codes, err, strings.TrimSpace(string(out)))
			}
		}
	}
}
