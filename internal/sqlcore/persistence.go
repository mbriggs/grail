package sqlcore

import (
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// ClockTimestamp reads wall time, including inside long-running transactions.
func ClockTimestamp[T any]() arel.Expr[T, time.Time] {
	return ast.Wrap[arel.Expr[T, time.Time]](ast.Expression[time.Time]{Write: ast.ClockTimestampNode})
}

// FilteredUpdateFor also requires the source to match the write policy's table.
func FilteredUpdateFor[T any](q arel.Select[T], schema, table string, fields ...arel.Assignment[T]) (arel.Mutation[T], error) {
	core, err := ast.Read(q).FilteredUpdateFor(schema, table, ast.ReadAll(fields))
	return ast.Wrap[arel.Mutation[T]](core), err
}

// FilteredUpdate accepts only a table and a WHERE clause. Dropping a join or
// limit could widen the write. Use an explicit mutation for more complex
// queries.
func FilteredUpdate[T any](q arel.Select[T], fields ...arel.Assignment[T]) (arel.Mutation[T], error) {
	core, err := ast.Read(q).FilteredUpdate(ast.ReadAll(fields))
	return ast.Wrap[arel.Mutation[T]](core), err
}

func FilteredDelete[T any](q arel.Select[T]) (arel.Mutation[T], error) {
	core, err := ast.Read(q).FilteredDelete()
	return ast.Wrap[arel.Mutation[T]](core), err
}

// FilteredDeleteFor also requires the source to match the write policy's table.
func FilteredDeleteFor[T any](q arel.Select[T], schema, table string) (arel.Mutation[T], error) {
	core, err := ast.Read(q).FilteredDeleteFor(schema, table)
	return ast.Wrap[arel.Mutation[T]](core), err
}

// BatchScope separates a relation's total limit from the per-page limit.
// Only joins to a referenced parent preserve the base row's uniqueness.
func BatchScope[T any](q arel.Select[T]) (base arel.Select[T], limit, offset int, err error) {
	data := ast.Read(q)
	limit, err = data.BatchScope()
	if data.Offset != nil {
		offset = *data.Offset
	}
	data.Offset, data.Limit = nil, nil
	return ast.Wrap[arel.Select[T]](data), limit, offset, err
}

// BatchBound compares a non-null cursor against the batch query's order.
// The predicate can also be applied to the unordered write target.
func BatchBound[T any](q arel.Select[T], values []any, before, inclusive bool) arel.Predicate[T] {
	return ast.Wrap[arel.Predicate[T]](ast.BatchBound(ast.Read(q).Order, values, before, inclusive))
}

// BatchTarget retains the original filters and projection. Pagination and
// ordering belong to the key query. A range cannot represent holes left by
// SKIP LOCKED, and probing an endpoint must not lock rows outside a page.
func BatchTarget[T any](q arel.Select[T], ranges bool) (arel.Select[T], error) {
	core, err := ast.Read(q).BatchTarget(ranges)
	return ast.Wrap[arel.Select[T]](core), err
}

// StatementTimestamp is stable across every row and column of a single write.
func StatementTimestamp[T any]() arel.Expr[T, time.Time] {
	return ast.Wrap[arel.Expr[T, time.Time]](ast.Expression[time.Time]{Write: ast.StatementTimestampNode})
}

// CalendarDate projects a clock expression to a native calendar date.
func CalendarDate[T any](v arel.Expr[T, time.Time]) arel.Expr[T, time.Time] {
	return ast.Wrap[arel.Expr[T, time.Time]](ast.Expression[time.Time]{Literal: ast.DateLiteral, Write: ast.CalendarDateNode(ast.Read(v).Write)})
}

// UTCTimestamp reads a clock as UTC, for a PostgreSQL column that keeps no zone.
func UTCTimestamp[T any](v arel.Expr[T, time.Time]) arel.Expr[T, time.Time] {
	return ast.Wrap[arel.Expr[T, time.Time]](ast.Expression[time.Time]{Write: ast.UTCTimestampNode(ast.Read(v).Write)})
}

// TimestampValue leaves the destination column to determine the SQL type.
func TimestampValue[T any](at time.Time) arel.Expr[T, time.Time] {
	return ast.Wrap[arel.Expr[T, time.Time]](ast.Expression[time.Time]{Write: ast.Value(at), Local: true})
}

// GroupedWriteScope turns a filtered group into a plain table filtered by
// membership in its key projection. The caller supplies the table's complete
// primary key and any SQLite index collations from the inspected schema.
func GroupedWriteScope[T any](q arel.Select[T], primary, collations []string) (arel.Select[T], error) {
	core, err := ast.Read(q).GroupedWriteScope(primary, collations)
	return ast.Wrap[arel.Select[T]](core), err
}
