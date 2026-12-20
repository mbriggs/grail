// Package formvalue binds controls with a specified textual format.
// Both SQL drivers and plain strings use the same wire representation.
package formvalue

import (
	"database/sql"
	"database/sql/driver"
	"reflect"

	"github.com/mbriggs/grail/model"
)

// Column permits a formatted control only when explicitly declared.
type Column[T any] struct {
	Name, Kind string
}

func (f Column[T]) FieldName(*T) string { return f.Name }

// Formatted distinguishes exact values from the existing decimal keyboard
// hint on approximate float64 controls.
func Formatted(kind string, t reflect.Type) bool {
	return kind == "uuid" || kind == "decimal" && t != reflect.TypeFor[float64]() && t != reflect.TypeFor[*float64]()
}

// Accepts checks that the explicit control and the SQL codec agree at
// registration. Using a fresh value also keeps the original row immutable.
func Accepts(kind string, typ reflect.Type) bool {
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	var probe string
	switch kind {
	case "decimal":
		probe = "-9007199254740993.010000000000000003"
	case "uuid":
		probe = "85545e2e-64f5-484d-a16a-6f197319cf45"
	default:
		return false
	}
	if typ == reflect.TypeFor[string]() {
		return true
	}
	if typ.Kind() != reflect.Struct || !typ.Implements(reflect.TypeFor[driver.Valuer]()) || !reflect.PointerTo(typ).Implements(reflect.TypeFor[sql.Scanner]()) {
		return false
	}
	value := reflect.New(typ).Elem()
	return Set(value, kind, probe) && Text(value) == probe
}

// Text reads the string representation used to seed a form. SQL NULL
// and unset draft values display as blank.
func Text(v reflect.Value) string {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return ""
		}
		v = v.Elem()
	}
	if v.Kind() == reflect.String {
		return v.String()
	}
	raw, err := v.Interface().(driver.Valuer).Value()
	if err != nil || raw == nil {
		return ""
	}
	s, _ := raw.(string)
	return s
}

// Copy decodes SQL-backed defaults into a fresh value so mutating a draft
// (for example a numeric coefficient) cannot change its authorized source.
func Copy(dst, src reflect.Value, text string) bool {
	if src.Kind() == reflect.Pointer {
		if src.IsNil() {
			dst.SetZero()
			return true
		}
		dst.Set(reflect.New(src.Type().Elem()))
		src, dst = src.Elem(), dst.Elem()
	}
	if src.Kind() == reflect.String || text == "" {
		dst.Set(src)
		return true
	}
	return dst.Addr().Interface().(sql.Scanner).Scan(text) == nil
}

// Set validates before invoking a SQL codec. In particular no exponent
// reaches an arbitrary precision parser. Normalize before uniqueness checks
// so that equivalent inputs agree even with SQLite TEXT affinity.
func Set(dst reflect.Value, kind, text string) bool {
	if dst.Kind() == reflect.Pointer {
		if text == "" {
			dst.SetZero()
			return true
		}
		next := reflect.New(dst.Type().Elem())
		if !Set(next.Elem(), kind, text) {
			return false
		}
		dst.Set(next)
		return true
	}
	parse := model.Decimal
	if kind == "uuid" {
		parse = model.UUID
	}
	s, ok := parse(text)
	if !ok {
		return false
	}
	if dst.Kind() == reflect.String {
		dst.SetString(s)
		return true
	}
	next := reflect.New(dst.Type())
	if err := next.Interface().(sql.Scanner).Scan(s); err != nil {
		return false
	}
	dst.Set(next.Elem())
	return true
}
