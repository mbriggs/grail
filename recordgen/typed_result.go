package recordgen

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/internal/naming"
)

// queryModel describes the fields shared with SQL. A full generated record also
// needs a snapshot before it can participate in change tracking.
type queryModel struct {
	fields   map[string]queryField
	snapshot bool
}

type queryField struct {
	SQLField
	bind string
}

func (g *generator) queryModel(file QueryFile, name string) (queryModel, error) {
	if model, ok := g.models[name]; ok {
		return model, nil
	}
	if file.Dir == "" {
		return queryModel{}, fmt.Errorf("unknown query struct %s", name)
	}
	files, err := os.ReadDir(file.Dir)
	if err != nil {
		return queryModel{}, err
	}
	for _, entry := range files {
		path := entry.Name()
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, ".gen.go") {
			continue
		}
		match, err := build.Default.MatchFile(file.Dir, path)
		if err != nil {
			return queryModel{}, err
		}
		if !match {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(file.Dir, path), nil, parser.SkipObjectResolution)
		if err != nil {
			return queryModel{}, err
		}
		if spec := findResultType(f, name); spec != nil {
			m, err := concreteResult(spec, name)
			if err == nil {
				g.models[name] = m
			}
			return m, err
		}
	}
	return queryModel{}, fmt.Errorf("unknown query struct %s", name)
}

func resultStruct(st *ast.StructType) (queryModel, error) {
	m := queryModel{fields: map[string]queryField{}}
	for _, field := range st.Fields.List {
		var tag string
		if field.Tag != nil {
			raw, err := strconv.Unquote(field.Tag.Value)
			if err != nil {
				return m, err
			}
			tag, _, _ = strings.Cut(reflect.StructTag(raw).Get("db"), ",")
		}
		if tag == "-" {
			continue
		}
		if len(field.Names) == 0 {
			return m, fmt.Errorf("embedded query fields require db:\"-\"")
		}
		for _, id := range field.Names {
			if !id.IsExported() {
				continue
			}
			key, bind := id.Name, naming.Snake(id.Name)
			if tag != "" {
				key, bind = GoName(tag), tag
			}
			if _, ok := m.fields[key]; ok {
				return m, fmt.Errorf("duplicate query field %s", key)
			}
			var typ bytes.Buffer
			if err := format.Node(&typ, token.NewFileSet(), field.Type); err != nil {
				return m, err
			}
			m.fields[key] = queryField{SQLField{id.Name, typ.String()}, bind}
		}
	}
	return m, nil
}

func (g *generator) into(target Target, file QueryFile, q *namedQuery, columns []SQLField) error {
	model, err := g.queryModel(file, q.into)
	if err != nil {
		return err
	}
	fields := maps.Clone(model.fields)
	q.snapshot = model.snapshot
	for i, col := range columns {
		key := GoName(col.Name)
		field, ok := fields[key]
		if !ok {
			return fmt.Errorf("unexpected or duplicate column %q for %s", col.Name, q.into)
		}
		if _, err := g.queryType(target, col, field.Type, true, false); err != nil {
			return err
		}
		q.columns[i] = field.SQLField
		delete(fields, key)
	}
	for _, f := range fields {
		return fmt.Errorf("missing %s.%s", q.into, f.Name)
	}
	return g.emitQuery(target, q)
}

func findResultType(f *ast.File, name string) *ast.TypeSpec {
	for _, decl := range f.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.TYPE {
			continue
		}
		for _, spec := range group.Specs {
			t := spec.(*ast.TypeSpec)
			if t.Name.Name != name {
				continue
			}
			return t
		}
	}
	return nil
}

func concreteResult(spec *ast.TypeSpec, name string) (queryModel, error) {
	st, ok := spec.Type.(*ast.StructType)
	if !ok || spec.TypeParams != nil {
		return queryModel{}, fmt.Errorf("%s must be a concrete struct", name)
	}
	return resultStruct(st)
}
