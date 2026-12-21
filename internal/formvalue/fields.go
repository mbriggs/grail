package formvalue

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"time"
)

var formName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9-]*$`)

// ValidName checks one tag or scope before constructing bracketed form keys.
func ValidName(name string) bool { return formName.MatchString(name) }

// Only traverse exported value embeddings. A pointer would let a failed
// edit mutate the caller's original through a shallow copy.
func valuePath(t reflect.Type, path []int) bool {
	for _, i := range path {
		f := t.Field(i)
		if !f.IsExported() || f.Type.Kind() != reflect.Struct {
			return false
		}
		t = f.Type
	}
	return true
}

// DatabaseField locates exactly one exported column behind value embeddings.
func DatabaseField(t reflect.Type, fields []reflect.StructField, name string) (reflect.StructField, bool) {
	var result reflect.StructField
	for _, f := range fields {
		if !f.IsExported() || f.Tag.Get("db") != name {
			continue
		}
		if name == "-" || result.Index != nil || !valuePath(t, f.Index[:len(f.Index)-1]) {
			return reflect.StructField{}, false
		}
		result = f
	}
	return result, result.Index != nil
}

// Field is one directly declared request field. Name is its wire name.
// Callers choose whether to require a label and a matching database column.
type Field struct {
	Name, Kind string
	Source     reflect.StructField
	Formatted  bool
}

// Fields resolves tags once in declaration order for both partial edits and
// complete HTML forms. A bad declaration invalidates the whole selection.
func Fields(t reflect.Type) ([]Field, error) {
	var fields []Field
	seen := make(map[string]bool)
	for i := range t.NumField() {
		f := t.Field(i)
		name, ok := f.Tag.Lookup("form")
		if !ok || name == "-" {
			continue
		}
		if !f.IsExported() || f.Anonymous || !ValidName(name) {
			return nil, fmt.Errorf("invalid record field %s", f.Name)
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate record field %s", name)
		}
		seen[name] = true
		field := Field{Source: f, Name: name, Kind: f.Tag.Get("control")}
		field.Formatted = Formatted(field.Kind, f.Type)
		if err := field.validateControl(); err != nil {
			return nil, err
		}
		fields = append(fields, field)
	}
	return fields, nil
}

func (f Field) validateControl() error {
	typ := f.Source.Type
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch f.Kind {
	case "":
	case "timestamp":
		if typ != reflect.TypeFor[time.Time]() {
			return errors.New("expected time.Time")
		}
	case "textarea", "email":
		if typ != reflect.TypeFor[string]() {
			return fmt.Errorf("invalid control for %s", f.Name)
		}
	case "decimal", "uuid":
		if f.Formatted && !Accepts(f.Kind, f.Source.Type) {
			return fmt.Errorf("invalid format %s", f.Kind)
		}
	default:
		return fmt.Errorf("invalid control for %s", f.Name)
	}
	return nil
}

// Blank clears a nullable field only when a single empty value was submitted.
func Blank(raw []string) bool { return len(raw) == 1 && raw[0] == "" }
