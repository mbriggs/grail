// Package core shares relation planning, identity and transaction callbacks across record adapters.
package core

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/sqlcore"
)

const defaultSize = 1000

type BatchOptions[T any] struct {
	Start, Finish *T
	Order         []arel.Order[*T]
	Size          int
	UseRanges     bool // InBatches only. Include matching keys between page boundaries.
}

type BatchKey struct {
	Columns, Collations []string
	Primary             bool
	IdentityOnly        bool // This key does not prove a unique cursor order.
}

type BatchSchema[T any] struct {
	Columns map[string]func(*T) any
	// IdentityColumns supplements Columns for keys that support equality
	// but cannot be used as batch cursors.
	IdentityColumns map[string]func(*T) any
	Keys            []BatchKey
}

func (s *BatchSchema[T]) Primary() BatchKey {
	if s != nil {
		for _, k := range s.Keys {
			if k.Primary {
				return k
			}
		}
	}
	return BatchKey{}
}

// Identity reads the complete key without assuming it can be ordered.
func (s *BatchSchema[T]) Identity(row *T) ([]any, error) {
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
func KeyExpr[T any](k BatchKey, i int) arel.Expr[*T, any] {
	field := arel.Column[*T, any](k.Columns[i]).Expr()
	if i < len(k.Collations) && k.Collations[i] != "" {
		field = sqlcore.SQLiteCollate(field, k.Collations[i])
	}
	return field
}

type part[T any] struct {
	read func(*T) any
	expr arel.Expr[*T, any]
	desc bool
}

func (s *BatchSchema[T]) cursor(order []arel.Order[*T]) ([]part[T], error) {
	if s == nil {
		return nil, errors.New("record: batch cursor requires generated key metadata")
	}
	if len(order) == 0 {
		for _, name := range s.Primary().Columns {
			order = append(order, arel.Column[*T, any](name).Asc())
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
		parts[i] = part[T]{expr: arel.Column[*T, any](name).Expr(), read: s.Columns[name], desc: desc}
	}
keys:
	for _, k := range s.Keys {
		if k.IdentityOnly || len(k.Columns) == 0 {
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

// BatchFetch may return the last cursor in its database representation if scanning
// into the model would lose key information (e.g. SQLite TEXT versus BLOB).
type BatchFetch[T any] func(arel.Select[*T], []arel.Term[*T]) ([]T, []any, error)

func Run[T any](ctx context.Context, q arel.Select[*T], d arel.Dialect, s *BatchSchema[T], opts BatchOptions[T], fetch BatchFetch[T], visit func([]T) error) error {
	if visit == nil || opts.UseRanges {
		return errors.New("record: loaded batches require a visitor and do not accept UseRanges")
	}
	return walk(ctx, q, d, s, opts, loadedPage, func(page arel.Select[*T], parts []part[T], _, _ int) (int, []any, error) {
		cursor := make([]arel.Term[*T], len(parts))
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
func walk[T any](ctx context.Context, q arel.Select[*T], d arel.Dialect, s *BatchSchema[T], opts BatchOptions[T], kind pageKind, step func(arel.Select[*T], []part[T], int, int) (int, []any, error)) error {
	if opts.Size < 0 {
		return errors.New("record: negative batch size")
	}
	if opts.Size == 0 {
		opts.Size = defaultSize
	}
	q, remaining, offset, err := sqlcore.BatchScope(q)
	if err != nil {
		return err
	}
	parts, err := s.cursor(slices.Clone(opts.Order))
	if err != nil {
		return err
	}
	q = orderCursor(q, parts)
	scope := q
	endpoints := 0
	for i, endpoint := range []*T{opts.Start, opts.Finish} {
		if endpoint == nil {
			continue
		}
		endpoints++
		v, boundErr := values(parts, endpoint)
		if boundErr != nil {
			return boundErr
		}
		q = q.Where(sqlcore.BatchBound(q, v, i == 1, true))
	}
	if sqlcore.IsNone(q) || remaining == 0 {
		_, _, err = q.BuildFor(d)
		return err
	}
	target, err := sqlcore.BatchTarget(scope, opts.UseRanges)
	if err != nil {
		return err
	}
	_, args, err := target.BuildFor(d)
	if err != nil {
		return err
	}
	opts.Size, err = kind.pageSize(opts.Size, len(parts), ParameterLimit(d)-len(args), remaining, endpoints, offset != 0)
	if err != nil {
		return err
	}
	return walkPages(ctx, q, parts, opts.Size, remaining, offset, step)
}

var ErrCursorPage = errors.New("record: invalid batch size from reader")

func walkPages[T any](ctx context.Context, q arel.Select[*T], parts []part[T], size, remaining, offset int, step func(arel.Select[*T], []part[T], int, int) (int, []any, error)) error {
	page := q
	if offset != 0 {
		page = page.Offset(offset)
	}
	const maxCursorPages = 1 << 24
	initial := remaining
	for index := range maxCursorPages {
		assert.That(index == 0 || offset == 0, "record: offset reused after cursor advancement")
		assert.That(initial <= 0 || remaining > 0 && remaining == initial-index*size, "record: cursor page budget")
		if err := ctx.Err(); err != nil {
			return err
		}
		n := size
		if remaining > 0 {
			n = min(n, remaining)
		}
		count, last, err := step(page.Limit(n), parts, n, offset)
		if err != nil {
			return err
		}
		if count < 0 || count > n {
			return ErrCursorPage
		}
		if count < n || remaining == count {
			return nil
		}
		if remaining > 0 {
			remaining -= count
		}
		assert.Equal(len(last), len(parts), "record: cursor width changed")
		offset = 0
		page = q.Where(sqlcore.BatchBound(q, last, false, false))
	}
	return errors.New("record: cursor page limit exhausted")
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
func (s *BatchSchema[T]) WriteScope(q arel.Select[*T]) (arel.Select[*T], error) {
	q = q.Project()
	if !sqlcore.Grouped(q) {
		return q, nil
	}
	key := s.Primary()
	for _, name := range key.Columns {
		if s.Columns[name] == nil && s.IdentityColumns[name] == nil {
			return arel.Select[*T]{}, errors.New("record: grouped write requires readable primary keys")
		}
	}
	return sqlcore.GroupedWriteScope(q, key.Columns, key.Collations)
}

func orderCursor[T any](q arel.Select[*T], parts []part[T]) arel.Select[*T] {
	for _, p := range parts {
		if p.desc {
			q = q.Order(p.expr.Desc())
		} else {
			q = q.Order(p.expr.Asc())
		}
	}
	return q
}
