// Package batch shares cursor planning between record adapters. The engine
// compares all values and the adapter scans and preloads each bounded page.
package batch

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"grail/arel"
)

const defaultSize = 1000

type Options[T any] struct {
	Size          int
	Order         []arel.Order[T]
	Start, Finish *T
	UseRanges     bool // InBatches only. Include matching keys between page boundaries.
}

type Key struct {
	Columns, Collations []string
	Primary             bool
}

type Schema[T any] struct {
	Keys    []Key
	Columns map[string]func(*T) any
	// IdentityColumns supplements Columns for keys that support equality
	// but cannot be used as batch cursors.
	IdentityColumns map[string]func(*T) any
}

func (s *Schema[T]) Primary() Key {
	if s != nil {
		for _, k := range s.Keys {
			if k.Primary {
				return k
			}
		}
	}
	return Key{}
}

// Identity reads the complete key without assuming it can be ordered.
func (s *Schema[T]) Identity(row *T) ([]any, error) {
	key := s.Primary()
	values := make([]any, len(key.Columns))
	for i, name := range key.Columns {
		read := s.Columns[name]
		if read == nil {
			read = s.IdentityColumns[name]
		}
		if read == nil || name == "" {
			return nil, errors.New("record: unreadable primary key column")
		}
		values[i] = read(row)
	}
	return snapshot(values)
}

// KeyExpr preserves the equivalence relation of a SQLite index even when
// it overrides the column's declared collation.
func KeyExpr[T any](k Key, i int) arel.Expr[T, any] {
	field := arel.ColumnExpr[T](k.Columns[i])
	if i < len(k.Collations) && k.Collations[i] != "" {
		field = arel.SQLiteCollate(field, k.Collations[i])
	}
	return field
}

type part[T any] struct {
	expr arel.Expr[T, any]
	read func(*T) any
	desc bool
}

func (s *Schema[T]) cursor(order []arel.Order[T]) ([]part[T], error) {
	if s == nil {
		return nil, errors.New("record: batch cursor requires generated key metadata")
	}
	if len(order) == 0 {
		for _, name := range s.Primary().Columns {
			order = append(order, arel.ColumnAsc[T](name))
		}
	}
	parts := make([]part[T], len(order))
	pos := make(map[string]int, len(order))
	for i, o := range order {
		name, desc := o.CursorColumn()
		if name == "" || s.Columns[name] == nil {
			return nil, fmt.Errorf("record: batch cursor %d must be a non-null, supported base column", i+1)
		}
		if _, ok := pos[name]; ok {
			return nil, fmt.Errorf("record: repeated batch column %q", name)
		}
		pos[name] = i
		parts[i] = part[T]{arel.ColumnExpr[T](name), s.Columns[name], desc}
	}
keys:
	for _, k := range s.Keys {
		if len(k.Columns) == 0 {
			continue
		}
		for _, name := range k.Columns {
			if _, ok := pos[name]; !ok {
				continue keys
			}
		}
		for j, name := range k.Columns {
			parts[pos[name]].expr = KeyExpr[T](k, j)
		}
		return parts, nil
	}
	return nil, errors.New("record: batch order must contain a primary or unconditional unique key")
}

// For (a ASC, b DESC), a strict continuation is a > x OR (a = x AND b < y).
// Only the final comparison changes for an inclusive endpoint.
func bound[T any](parts []part[T], values []any, before, inclusive bool) arel.Predicate[T] {
	var tail arel.Predicate[T]
	for i := len(parts) - 1; i >= 0; i-- {
		p := parts[i]
		v := values[i]
		lt := p.desc != before
		if i == len(parts)-1 && inclusive {
			if lt {
				tail = p.expr.Lte(v)
			} else {
				tail = p.expr.Gte(v)
			}
			continue
		}
		cmp := p.expr.Gt(v)
		if lt {
			cmp = p.expr.Lt(v)
		}
		if i != len(parts)-1 {
			cmp = cmp.Or(p.expr.Eq(v).And(tail))
		}
		tail = cmp
	}
	return tail
}

func values[T any](parts []part[T], row *T) ([]any, error) {
	v := make([]any, len(parts))
	for i, p := range parts {
		v[i] = p.read(row)
	}
	return snapshot(v)
}

// snapshot owns a newly collected tuple before it escapes into an immutable
// predicate or a visitor. NULL is not an identity or an ordering boundary.
func snapshot(v []any) ([]any, error) {
	for i, x := range v {
		if nullKey(x) {
			return nil, errors.New("record: NULL key component")
		}
		if b, ok := x.([]byte); ok {
			v[i] = bytes.Clone(b)
		}
		if valuer, ok := x.(driver.Valuer); ok {
			raw, err := valuer.Value()
			if err != nil {
				return nil, err
			}
			if nullKey(raw) {
				return nil, errors.New("record: NULL key component")
			}
		}
	}
	return v, nil
}

func nullKey(x any) bool {
	if x == nil {
		return true
	}
	v := reflect.ValueOf(x)
	return (v.Kind() == reflect.Pointer || v.Kind() == reflect.Slice) && v.IsNil()
}

// Fetch may return the last cursor in its database representation if scanning
// into the model would lose key information (e.g. SQLite TEXT versus BLOB).
type Fetch[T any] func(arel.Select[T], []arel.Term[T]) ([]T, []any, error)

func Run[T any](ctx context.Context, q arel.Select[T], d arel.Dialect, s *Schema[T], opts Options[T], fetch Fetch[T], visit func([]T) error) error {
	if visit == nil || opts.UseRanges {
		return errors.New("record: loaded batches require a visitor and do not accept UseRanges")
	}
	return walk(ctx, q, d, s, opts, loaded, func(page arel.Select[T], parts []part[T], _ int) (int, []any, error) {
		cursor := make([]arel.Term[T], len(parts))
		for i, p := range parts {
			cursor[i] = p.expr
		}
		rows, last, err := fetch(page, cursor)
		if err != nil || len(rows) == 0 {
			return 0, nil, err
		}
		// Snapshot before user code can change the last record.
		if last != nil {
			if len(last) != len(parts) {
				return 0, nil, errors.New("record: incomplete batch key")
			}
			last, err = snapshot(last)
		} else {
			last, err = values(parts, &rows[len(rows)-1])
		}
		if err != nil {
			return 0, nil, err
		}
		return len(rows), last, visit(rows)
	})
}

// walk owns the bounds, ordering, total limit and first-page offset for
// both loaded records and relation-valued batches.
func walk[T any](ctx context.Context, q arel.Select[T], d arel.Dialect, s *Schema[T], opts Options[T], kind pageKind, step func(arel.Select[T], []part[T], int) (int, []any, error)) error {
	if opts.Size < 0 {
		return errors.New("record: negative batch size")
	}
	if opts.Size == 0 {
		opts.Size = defaultSize
	}
	remaining, err := q.BatchScope()
	if err != nil {
		return err
	}
	parts, err := s.cursor(slices.Clone(opts.Order))
	if err != nil {
		return err
	}
	for _, p := range parts {
		if p.desc {
			q = q.Order(p.expr.Desc())
		} else {
			q = q.Order(p.expr.Asc())
		}
	}
	scope := q
	endpoints := 0
	for i, endpoint := range []*T{opts.Start, opts.Finish} {
		if endpoint == nil {
			continue
		}
		endpoints++
		v, err := values(parts, endpoint)
		if err != nil {
			return err
		}
		q = q.Where(bound(parts, v, i == 1, true))
	}
	if q.IsNone() || remaining == 0 {
		_, _, err := q.BuildFor(d)
		return err
	}
	target, err := scope.BatchTarget(opts.UseRanges)
	if err != nil {
		return err
	}
	_, args, err := target.BuildFor(d)
	if err != nil {
		return err
	}
	_, noOffset := q.BatchEndpoint(1)
	if noOffset {
		q = q.WithoutOffset()
	}
	opts.Size, err = kind.pageSize(opts.Size, len(parts), ParameterLimit(d)-len(args), remaining, endpoints, !noOffset)
	if err != nil {
		return err
	}
	page := q
	base := q.WithoutOffset()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := opts.Size
		if remaining > 0 {
			n = min(n, remaining)
		}
		count, last, err := step(page.Limit(n), parts, n)
		if err != nil {
			return err
		}
		if count < n || remaining == count {
			break
		}
		if remaining > 0 {
			remaining -= count
		}
		page = base.Where(bound(parts, last, false, false))
	}
	return nil
}

func Each[T any](ctx context.Context, visit func(*T) error) func([]T) error {
	if visit == nil {
		return nil
	}
	return func(rows []T) error {
		for i := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := visit(&rows[i]); err != nil {
				return err
			}
		}
		return nil
	}
}

// WriteScope keeps simple writes direct. Grouped writes select complete keys
// from the original page, including any joins and aggregate predicates.
func (s *Schema[T]) WriteScope(q arel.Select[T]) (arel.Select[T], error) {
	q = q.Project()
	if !q.Grouped() {
		return q, nil
	}
	key := s.Primary()
	for _, name := range key.Columns {
		if s.Columns[name] == nil && s.IdentityColumns[name] == nil {
			return arel.Select[T]{}, errors.New("record: grouped write requires readable non-null primary keys")
		}
	}
	return q.GroupedWriteScope(key.Columns, key.Collations)
}
