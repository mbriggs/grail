package params

import (
	"reflect"

	"github.com/mbriggs/grail/internal/formvalue"
	"github.com/mbriggs/grail/model"
)

// Tagged selects the directly declared fields of a request struct with
// explicit form:"name" tags. Untagged fields, promoted fields and form:"-"
// are ignored. Use Permit for a subset of a shared record instead.
func Tagged[T any](root string) Selection[T] {
	s := Selection[T]{root: root}
	t := reflect.TypeFor[T]()
	if t.Kind() != reflect.Struct || !formvalue.ValidName(root) {
		s.policy.AddBase("unsupported", "Invalid form definition.")
		return s
	}
	fields, err := formvalue.Fields(t)
	if err != nil {
		s.policy.AddBase("unsupported", err.Error())
		return s
	}
	for _, meta := range fields {
		f, name, kind := meta.Source, meta.Name, meta.Kind
		var col model.Attribute[T]
		var assign setter
		if meta.Formatted {
			col, assign = formvalue.Column[T]{Name: name, Kind: kind}, formatted(kind)
		} else {
			col, assign = binding[T](nil, name, f.Type)
			if kind == "timestamp" {
				assign = setTimestamp
			}
		}
		if assign == nil {
			s.policy.AddBase("unsupported", "Invalid form field "+f.Name+".")
			continue
		}
		s.fields = append(s.fields, field[T]{column: col, name: name, key: root + "[" + name + "]", index: f.Index, assign: assign})
	}
	return s
}
