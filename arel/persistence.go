package arel

import (
	"errors"
	"slices"
	"strings"
	"time"
)

var likeEscapes = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// EscapeLike quotes a literal using PostgreSQL's default LIKE escape.
func EscapeLike(value string) string { return likeEscapes.Replace(value) }

// ClockTimestamp reads wall time, including inside long-running transactions.
func ClockTimestamp[T any]() Expr[T, time.Time] {
	return Expr[T, time.Time]{func(c *compiler, _ string) {
		c.postgresOnly("clock_timestamp()")
		c.WriteString("clock_timestamp()")
	}}
}

// ExistsSQL retains DISTINCT, LIMIT and OFFSET. Ordering alone cannot
// change whether a row exists.
func (q Select[T]) ExistsSQL() (string, []any) {
	text, args, _ := q.BuildExists()
	return text, args
}

func (q Select[T]) BuildExists() (string, []any, error) {
	if len(q.distinctOn) == 0 {
		q.order = nil
	}
	var c compiler
	c.WriteString("SELECT EXISTS (")
	q.appendSQL(&c)
	c.WriteByte(')')
	return c.result()
}

func (q Select[T]) Reorder(orders ...Order[T]) Select[T] {
	q.order = slices.Clone(orders)
	return q
}

// FilteredUpdateFor also requires the source to match the write policy's table.
func (q Select[T]) FilteredUpdateFor(schema, table string, fields ...Assignment[T]) (Mutation[T], error) {
	if q.from.schema != schema || q.from.name != table {
		return Mutation[T]{}, errors.New("update scope belongs to another table")
	}
	return q.FilteredUpdate(fields...)
}

// Filtered writes accept only a table and WHERE. Dropping a join or limit
// could widen a write. Use an explicit mutation for more complex shapes.
func (q Select[T]) FilteredUpdate(fields ...Assignment[T]) (Mutation[T], error) {
	return q.filtered(Update[T](q.from.schema, q.from.name).Set(fields...))
}
func (q Select[T]) FilteredDelete() (Mutation[T], error) {
	return q.filtered(Delete[T](q.from.schema, q.from.name))
}
func (q Select[T]) filtered(m Mutation[T]) (Mutation[T], error) {
	if len(q.filters) == 0 || q.from.name == "" || q.from.function || q.derived != nil || q.alias != "" || q.lock != "" || q.wait != "" || len(q.ctes) > 0 || len(q.joins) > 0 || q.distinct || len(q.distinctOn) > 0 || len(q.projects) > 0 || len(q.group) > 0 || len(q.having) > 0 || len(q.order) > 0 || q.limit != nil || q.offset != nil {
		return Mutation[T]{}, errors.New("bulk write requires a table with only WHERE filters")
	}
	return m.Where(q.filters...), nil
}

// BatchScope separates a relation's total limit from the per-page limit.
// Only joins to a referenced parent preserve the base row's uniqueness.
func (q Select[T]) BatchScope() (limit int, err error) {
	if q.from.name == "" || q.from.function || q.derived != nil || len(q.group) > 0 || len(q.having) > 0 || len(q.distinctOn) > 0 {
		return 0, errors.New("arel: batching requires a base table")
	}
	for _, j := range q.joins {
		if !j.parent {
			return 0, errors.New("arel: join may duplicate batch keys")
		}
	}
	if len(q.order) != 0 {
		return 0, errors.New("arel: clear scoped order with Reorder and specify the batch cursor")
	}
	if q.offset != nil && *q.offset < 0 || q.limit != nil && *q.limit < 0 {
		return 0, errors.New("arel: negative pagination bound")
	}
	if q.limit == nil {
		return -1, nil
	}
	return *q.limit, nil
}

// WithoutOffset clears the initial skip when advancing a keyset cursor.
func (q Select[T]) WithoutOffset() Select[T] { q.offset = nil; return q }

// BatchTarget retains the original filters and projection. Pagination and
// ordering belong to the key query. A range cannot represent holes left by
// SKIP LOCKED, and probing an endpoint must not lock rows outside a page.
func (q Select[T]) BatchTarget(ranges bool) (Select[T], error) {
	if ranges && q.lock != "" {
		return Select[T]{}, errors.New("arel: use exact batch keys with row locks")
	}
	q.limit, q.offset, q.order = nil, nil, nil
	q.lock, q.wait = "", ""
	return q, nil
}

// BatchEndpoint can probe a full page with a single key. An initial offset
// also needs a lower bound, so that page must read the selected keys.
func (q Select[T]) BatchEndpoint(size int) (Select[T], bool) {
	if size < 1 || (q.offset != nil && *q.offset != 0) {
		return q, false
	}
	return q.Limit(1).Offset(size - 1), true
}

// StatementTimestamp is stable across every row and column of a single write.
func StatementTimestamp[T any]() Expr[T, time.Time] {
	return Expr[T, time.Time]{func(c *compiler, _ string) {
		if c.dialect == SQLite {
			c.WriteString("CURRENT_TIMESTAMP")
		} else {
			c.WriteString("statement_timestamp()")
		}
	}}
}

// CalendarDate projects a clock expression to a native calendar date.
func CalendarDate[T any](v Expr[T, time.Time]) Expr[T, time.Time] {
	return Expr[T, time.Time]{func(c *compiler, s string) {
		if c.dialect == SQLite {
			c.WriteString("date(")
			v.write(c, s)
			c.WriteByte(')')
		} else {
			c.WriteString("CAST(")
			v.write(c, s)
			c.WriteString(" AS date)")
		}
	}}
}

// TimestampValue binds directly in the destination column's type. SQLite
// drivers can serialize Go zone names that they cannot parse on readback.
func TimestampValue[T any](at time.Time) Expr[T, time.Time] {
	return Expr[T, time.Time]{func(c *compiler, _ string) {
		if c.dialect == SQLite {
			c.bind(at.UTC())
		} else {
			c.bind(at)
		}
	}}
}
