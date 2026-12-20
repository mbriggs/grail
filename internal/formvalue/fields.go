package formvalue

import (
	"reflect"
	"regexp"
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
