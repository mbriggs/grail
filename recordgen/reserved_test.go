package recordgen

import (
	"reflect"
	"testing"

	"grail/record"
	"grail/record/sqlite"
)

// A generated field must never hide a promoted relation method. Check both
// adapters without making the generator depend on either runtime.
func TestReservedRelationMethods(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeFor[*record.Relation[struct{}]](), reflect.TypeFor[*sqlite.Relation[struct{}]]()} {
		for i := 0; i < typ.NumMethod(); i++ {
			name := typ.Method(i).Name
			if !reserved(name) {
				t.Errorf("a column or association can shadow %v.%s", typ, name)
			}
		}
	}
}
