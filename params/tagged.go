package params

import (
	"reflect"
	"regexp"
	"time"

	"github.com/mbriggs/grail/internal/formvalue"
)

var formName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9-]*$`)

// Tagged selects the directly declared fields of a request struct with
// explicit form:"name" tags. Untagged fields, promoted fields and form:"-"
// are ignored. Use Permit for a subset of a shared record instead.
func Tagged[T any](root string) Selection[T] {
	s := Selection[T]{root: root}
	t := reflect.TypeFor[T]()
	if t.Kind() != reflect.Struct || !formName.MatchString(root) {
		s.policy.AddBase("unsupported", "Invalid form definition.")
		return s
	}
	seen := make(map[string]bool)
	for i := range t.NumField() {
		f := t.Field(i)
		name, ok := f.Tag.Lookup("form")
		if !ok || name == "-" {
			continue
		}
		kind := f.Tag.Get("control")
		col, assign := binding[T](nil, name, f.Type)
		switch {
		case formvalue.Formatted(kind, f.Type):
			formattedColumn := formvalue.Column[T]{Name: name, Kind: kind}
			col, assign = binding[T](formattedColumn, name, f.Type)
		case kind == "timestamp":
			if f.Type != reflect.TypeFor[time.Time]() && f.Type != reflect.TypeFor[*time.Time]() {
				s.policy.AddBase("unsupported", "Expected time.Time for "+f.Name+".")
				continue
			}
			assign = setTimestamp
		}
		if !f.IsExported() || f.Anonymous || !formName.MatchString(name) || assign == nil {
			s.policy.AddBase("unsupported", "Invalid form field "+f.Name+".")
			continue
		}
		if seen[name] {
			s.policy.AddCode(col, "duplicate", "Field permitted twice.")
			continue
		}
		seen[name] = true
		s.fields = append(s.fields, field[T]{column: col, name: name, key: root + "[" + name + "]", index: f.Index, assign: assign})
	}
	return s
}
