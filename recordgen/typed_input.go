package recordgen

import (
	"fmt"
	"go/token"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Bindings follow the SQL placeholders. The function parameters stay in
// declaration order, even when several bindings refer to the same struct.
type queryBinding struct {
	name  string
	field SQLField
	index int
}

func (b queryBinding) argument(q *namedQuery) SQLField {
	p := q.params[b.index]
	if b.field.Name != "" {
		return SQLField{p.Name + "." + b.field.Name, b.field.Type}
	}
	return p
}

func queryScalar(typ string) bool {
	if typ == "int" {
		return true
	}
	for _, t := range goTypes {
		if t == typ {
			return true
		}
	}
	return false
}

func (g *generator) parameters(file QueryFile, q *namedQuery) error {
	seen := map[string]bool{}
	for i, p := range q.params {
		if err := validateParameter(p, seen); err != nil {
			return err
		}
		if q.mode == ":each" && p.Name == "visit" {
			return fmt.Errorf("reserved parameter name %q", p.Name)
		}
		seen[p.Name] = true
		if !token.IsIdentifier(p.Type) || queryScalar(p.Type) || g.enumType(p.Type) {
			q.bindings = append(q.bindings, queryBinding{name: p.Name, index: i})
			continue
		}
		if err := g.bindStruct(file, q, i); err != nil {
			return fmt.Errorf("parameter %s: %w", p.Name, err)
		}
	}
	names := map[string]string{}
	for _, b := range q.bindings {
		if prev, ok := names[b.name]; ok {
			return fmt.Errorf("%s and %s both bind %q", prev, b.argument(q).Name, b.name)
		}
		names[b.name] = b.argument(q).Name
	}
	return nil
}

func (g *generator) bindStruct(file QueryFile, q *namedQuery, index int) error {
	p := q.params[index]
	model, err := g.queryModel(file, p.Type)
	if err != nil {
		return err
	}
	if len(model.fields) == 0 {
		return fmt.Errorf("%s has no fields to bind", p.Type)
	}
	for _, key := range slices.Sorted(maps.Keys(model.fields)) {
		field := model.fields[key]
		// A SQL binding can be a Go keyword, for example :type.
		first, _ := utf8.DecodeRuneInString(field.bind)
		if !unicode.IsLetter(first) || !token.IsIdentifier("_"+field.bind) {
			return fmt.Errorf("%s.%s: invalid SQL parameter name %q", p.Type, field.Name, field.bind)
		}
		q.bindings = append(q.bindings, queryBinding{name: field.bind, index: index, field: field.SQLField})
	}
	return nil
}

func (g *generator) enumType(typ string) bool {
	for name := range g.enums {
		_, base, _ := strings.Cut(name, ".")
		if GoName(base) == typ {
			return true
		}
	}
	return false
}
