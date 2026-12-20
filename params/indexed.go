package params

import (
	"errors"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Indexed describes one bounded collection of bracket-indexed form fields.
// Each parent gets its own limit for each nested collection.
type Indexed struct {
	// IssueName overrides the collection name in submitted error paths.
	IssueName string
	Nested    map[string]Indexed
	Fields    []string
	Limit     int
}

// IndexedRow retains the original field prefix and the zero-based position
// in submission order (numeric index order, including blank rows).
type IndexedRow struct {
	path     string
	Values   url.Values
	Children map[string][]IndexedRow
	Scope    string
	Position int
}

// ErrIndexed indicates malformed controls, duplicates or a row limit violation.
var ErrIndexed = errors.New("params: invalid indexed field or row limit exceeded")

// ErrRowConflict means a submitted identity is absent from the authorized
// collection. Do not distinguish a concurrent deletion from a foreign row.
var ErrRowConflict = errors.New("params: submitted row is outside the current collection")

type indexedGroup map[string]*indexedEntry
type indexedEntry struct {
	nested map[string]indexedGroup
	IndexedRow
}

// Parse ignores unrelated keys and rejects undeclared fields under prefix.
// An index groups controls. It never supplies a slice size or a record ID.
// Scalar multiplicity and value validation belong to the control binder.
func (spec Indexed) Parse(prefix string, values url.Values) ([]IndexedRow, error) {
	rows := indexedGroup{}
	for key, raw := range values {
		tail, ok := strings.CutPrefix(key, prefix)
		// A bare name can be a prefix of a sibling field. A bracketed
		// path already names a complete control, so reject malformed suffixes.
		if !ok || !strings.HasSuffix(prefix, "]") && tail != "" && tail[0] != '[' {
			continue
		}
		if !rows.add(spec, key, tail, raw) {
			return nil, ErrIndexed
		}
	}
	name := prefix
	if i := strings.LastIndexByte(prefix, '['); i >= 0 {
		name = strings.TrimSuffix(prefix[i+1:], "]")
	}
	return rows.ordered(spec, "", name), nil
}

func (rows indexedGroup) add(spec Indexed, key, tail string, raw []string) bool {
	scope, name, rest, ok := indexedField(key, tail)
	if !ok {
		return false
	}
	row := rows[scope]
	if row == nil {
		if len(rows) >= spec.Limit {
			return false
		}
		row = &indexedEntry{IndexedRow: IndexedRow{Scope: scope, Values: url.Values{}}}
		rows[scope] = row
	}
	if rest == "" && slices.Contains(spec.Fields, name) {
		row.Values[name] = raw
		return true
	}
	child, ok := spec.Nested[name]
	if !ok {
		return false
	}
	if row.nested == nil {
		row.nested = map[string]indexedGroup{}
	}
	if row.nested[name] == nil {
		row.nested[name] = indexedGroup{}
	}
	return row.nested[name].add(child, key, rest, raw)
}

// IssuePath returns the submitted position for model.Errors.Import.
// Sparse indexes are ranked before ignoring blank or deleted rows.
func (row *IndexedRow) IssuePath() string {
	if row == nil {
		return ""
	}
	return row.path
}

func (rows indexedGroup) ordered(spec Indexed, parent, name string) []IndexedRow {
	if spec.IssueName != "" {
		name = spec.IssueName
	}
	if parent != "" {
		name = parent + "." + name
	}
	keys := slices.SortedFunc(maps.Keys(rows), func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	out := make([]IndexedRow, len(keys))
	for i, k := range keys {
		row := rows[k]
		out[i] = row.IndexedRow
		out[i].Position = i
		out[i].path = name + "[" + strconv.Itoa(i) + "]"
		if len(row.nested) > 0 {
			out[i].Children = make(map[string][]IndexedRow, len(row.nested))
			for name, group := range row.nested {
				out[i].Children[name] = group.ordered(spec.Nested[name], out[i].path, name)
			}
		}
	}
	return out
}

func indexedField(key, tail string) (scope, name, rest string, ok bool) {
	digits, field, ok := strings.Cut(tail, "]")
	digits, bracket := strings.CutPrefix(digits, "[")
	if !ok || !bracket || digits == "" || len(digits) > 1 && digits[0] == '0' {
		return "", "", "", false
	}
	for _, d := range digits {
		if d < '0' || d > '9' {
			return "", "", "", false
		}
	}
	scope = key[:len(key)-len(field)]
	name, rest, ok = strings.Cut(field, "]")
	name, bracket = strings.CutPrefix(name, "[")
	if !ok || !bracket || name == "" {
		return "", "", "", false
	}
	return scope, name, rest, true
}

// MatchIndexed aligns submissions with fixed, authorized slots such as the
// warehouses in a stock form. The key must be a unique, nonempty scalar.
// Unsubmitted slots remain nil. Unknown or repeated keys reject the edit.
func MatchIndexed[T any](rows []IndexedRow, key string, slots []T, identity func(T) string) ([]*IndexedRow, error) {
	positions := make(map[string]int, len(slots))
	for i, slot := range slots {
		k := identity(slot)
		if _, dup := positions[k]; dup || k == "" {
			return nil, ErrIndexed
		}
		positions[k] = i
	}
	matched := make([]*IndexedRow, len(slots))
	for i := range rows {
		k, err := Scalar[string](rows[i].Values[key])
		if err != nil || k == "" {
			return nil, ErrIndexed
		}
		pos, ok := positions[k]
		if !ok {
			return nil, ErrRowConflict
		}
		if matched[pos] != nil {
			return nil, ErrIndexed
		}
		matched[pos] = &rows[i]
	}
	return matched, nil
}

// Scoped returns the row's controls under a new prefix for redisplay.
// Nil rows remain unsubmitted. Repeated values are retained for validation.
func (row *IndexedRow) Scoped(prefix string) url.Values {
	if row == nil {
		return nil
	}
	v := make(url.Values, len(row.Values))
	for field, raw := range row.Values {
		v[prefix+"["+field+"]"] = raw
	}
	return v
}
