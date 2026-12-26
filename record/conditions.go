package record

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// Counts counts the rows of src that meet each condition, in one query. Every
// name is in the result, also at zero. A comparison with NULL counts as no.
//
// The counts cover the whole scope with its joins, so a limit, offset, group,
// DISTINCT or row lock is an error. Use [arel.True] for the total.
func Counts[T any](ctx context.Context, db DB, src arel.Scope[*T], conditions map[string]arel.Predicate[*T]) (map[string]int64, error) {
	names := slices.Sorted(maps.Keys(conditions))
	q, err := sqlcore.ConditionCounts(src, names, conditions)
	if err != nil {
		return nil, err
	}
	text, args, err := buildConditions(db, src, q)
	if err != nil {
		return nil, err
	}
	counts := make([]int64, len(names))
	if len(names) > 0 && !sqlcore.IsNone(q) {
		dest := make([]any, len(names))
		for i := range counts {
			dest[i] = &counts[i]
		}
		if err := ScanRow(ctx, db, text, args, dest...); err != nil {
			return nil, err
		}
	}
	result := make(map[string]int64, len(names))
	for i, name := range names {
		result[name] = counts[i]
	}
	return result, nil
}

// Matched holds the keys that [Matches] read, and which conditions each row met.
type Matched[K comparable] struct {
	columns map[string]int
	rows    map[K]int
	keys    []K
	met     []bool // one per condition, row after row
}

// Matches reads the key of every row in src and which conditions the row
// meets, in one query. A condition never removes a row. All the keys are held
// in memory, so use [Counts] when only the numbers matter.
//
// The key identifies one row: a NULL or repeated key is an error, so test a
// child table with [arel.Exists] rather than a join. It can be an integer, a
// string or a UUID. A limit, offset and order choose the rows that are read. A
// group, DISTINCT or row lock is an error.
func Matches[T any, K comparable](ctx context.Context, db DB, src arel.Scope[*T], key arel.ScalarField[*T, K], conditions map[string]arel.Predicate[*T]) (*Matched[K], error) {
	if key == nil {
		return nil, errors.New("record: Matches needs a key column")
	}
	if kind := reflect.TypeFor[K](); !keyType(kind) {
		return nil, fmt.Errorf("record: Matches can't compare keys of type %s", kind)
	}
	names := slices.Sorted(maps.Keys(conditions))
	q, err := sqlcore.ConditionRows(src, arel.ColumnOf(key), names, conditions)
	if err != nil {
		return nil, err
	}
	text, args, err := buildConditions(db, src, q)
	if err != nil {
		return nil, err
	}
	m := &Matched[K]{columns: make(map[string]int, len(names)), rows: map[K]int{}}
	for i, name := range names {
		m.columns[name] = i
	}
	if sqlcore.IsNone(q) || sqlcore.LimitZero(q) {
		return m, nil
	}
	var null bool
	met := make([]bool, len(names))
	dest := []any{nil, &null}
	for i := range met {
		dest = append(dest, &met[i])
	}
	err = VisitRows(ctx, db, text, args, func(row Scanner) error {
		var id K
		dest[0] = &id
		if scanErr := row.Scan(dest...); scanErr != nil {
			return scanErr
		}
		if null {
			return errors.New("record: Matches read a NULL key")
		}
		return m.add(id, met)
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Matched[K]) add(id K, met []bool) error {
	if _, ok := m.rows[id]; ok {
		return fmt.Errorf("record: Matches read key %v twice; use a key that is unique in this query", id)
	}
	m.rows[id] = len(m.keys)
	m.keys = append(m.keys, id)
	m.met = append(m.met, met...)
	return nil
}

// Count returns how many rows meet all the named conditions. Without names it
// counts every row that was read.
func (m *Matched[K]) Count(names ...string) (int64, error) {
	columns, err := m.find(names)
	if err != nil {
		return 0, err
	}
	var n int64
	for row := range m.keys {
		if m.meets(row, columns) {
			n++
		}
	}
	return n, nil
}

// Has reports whether the row with this key meets all the named conditions.
// Without names it reports whether the row was read. Keys compare as Go values,
// so pass text exactly as the database holds it, even in a column that ignores case.
func (m *Matched[K]) Has(key K, names ...string) (bool, error) {
	columns, err := m.find(names)
	if err != nil {
		return false, err
	}
	row, ok := m.rows[key]
	return ok && m.meets(row, columns), nil
}

// All returns the keys of the rows that meet all the named conditions, in
// query order. Without names it returns every key that was read.
func (m *Matched[K]) All(names ...string) ([]K, error) {
	columns, err := m.find(names)
	if err != nil {
		return nil, err
	}
	keys := []K{}
	for row, key := range m.keys {
		if m.meets(row, columns) {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// Names can come from a request or a saved rule. A wrong one must not read as no.
func (m *Matched[K]) find(names []string) ([]int, error) {
	columns := make([]int, len(names))
	for i, name := range names {
		column, ok := m.columns[name]
		if !ok {
			return nil, fmt.Errorf("record: no condition named %q", name)
		}
		columns[i] = column
	}
	return columns, nil
}

func (m *Matched[K]) meets(row int, columns []int) bool {
	for _, column := range columns {
		if !m.met[row*len(m.columns)+column] {
			return false
		}
	}
	return true
}

func buildConditions[T any](db DB, src arel.Scope[*T], q arel.Select[*T]) (string, []any, error) {
	dialect := projectionDialect(db)
	if own, ok := scopeDialect(src); ok {
		if db != nil && dialect != own {
			return "", nil, ErrDialectMismatch
		}
		dialect = own
	}
	return q.BuildFor(dialect)
}

// scopeDialect reports the database of a generated scope. A plain select has none.
func scopeDialect[T any](src arel.Scope[*T]) (arel.Dialect, bool) {
	switch s := src.(type) {
	case Relation[T]:
		return s.dialect, true
	case Collection[T]:
		return s.definition().Dialect, true
	}
	return 0, false
}

// keyType accepts integers, strings, UUIDs and their nullable forms, such as
// pgtype.UUID. Other types can hold equal values that == tells apart.
func keyType(t reflect.Type) bool {
	switch kind := t.Kind(); {
	case kind == reflect.Struct:
		values := 0
		for field := range t.Fields() {
			if field.Type.Kind() == reflect.Bool {
				continue
			}
			if values++; !keyType(field.Type) {
				return false
			}
		}
		return values == 1
	case kind == reflect.Array:
		return t.Len() == 16 && t.Elem().Kind() == reflect.Uint8
	default:
		return kind == reflect.String || kind >= reflect.Int && kind <= reflect.Uint64
	}
}
