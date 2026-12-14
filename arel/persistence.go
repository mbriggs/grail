package arel

import (
	"errors"
	"slices"
	"strings"
	"time"
)

var likeEscapes = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// EscapeLike quotes a literal for Like, including patterns on computed expressions.
func EscapeLike(value string) string { return likeEscapes.Replace(value) }

func clockTimestampNode(c *compiler, _ string) {
	c.postgresOnly("clock_timestamp()")
	c.WriteString("clock_timestamp()")
}

// ClockTimestamp reads wall time, including inside long-running transactions.
func ClockTimestamp[T any]() Expr[T, time.Time] { return Expr[T, time.Time]{write: clockTimestampNode} }

// ExistsSQL retains DISTINCT, LIMIT and OFFSET. Ordering alone cannot
// change whether a row exists.
func (q Select[T]) ExistsSQL() (string, []any) {
	text, args, _ := q.core.buildExists()
	return text, args
}

//go:noinline
func (q selectCore) buildExists() (string, []any, error) {
	if len(q.distinctOn) == 0 {
		q.order = nil
	}
	var c compiler
	c.WriteString("SELECT EXISTS (")
	q.appendSQL(&c)
	c.WriteByte(')')
	return c.result()
}

func (q Select[T]) BuildExists() (string, []any, error) { return q.core.buildExists() }

func (q Select[T]) Reorder(orders ...Order[T]) Select[T] {
	q.core.order = unwrapOrders(orders)
	return q
}

//go:noinline
func (q selectCore) filteredUpdateFor(schema, table string, fields []assignCore) (mutationCore, error) {
	if q.from.schema != schema || q.from.name != table {
		return mutationCore{}, errors.New("update scope belongs to another table")
	}
	return q.filteredUpdate(fields)
}

//go:noinline
func (q selectCore) filteredUpdate(fields []assignCore) (mutationCore, error) {
	return q.filtered(mutationCore{kind: "UPDATE", table: q.from, assignments: fields})
}

//go:noinline
func (q selectCore) filteredDelete() (mutationCore, error) {
	return q.filtered(mutationCore{kind: "DELETE FROM", table: q.from})
}

//go:noinline
func (q selectCore) filtered(m mutationCore) (mutationCore, error) {
	if len(q.filters) == 0 || q.from.name == "" || q.from.function || q.derived != nil || q.alias != "" || q.lock != "" || q.wait != "" || len(q.ctes) > 0 || len(q.joins) > 0 || q.distinct || len(q.distinctOn) > 0 || len(q.projects) > 0 || len(q.group) > 0 || len(q.having) > 0 || len(q.order) > 0 || q.limit != nil || q.offset != nil {
		return mutationCore{}, errors.New("bulk write requires a table with only WHERE filters")
	}
	m.filters = append(m.filters, q.filters...)
	return m, nil
}

// FilteredUpdateFor also requires the source to match the write policy's table.
func (q Select[T]) FilteredUpdateFor(schema, table string, fields ...Assignment[T]) (Mutation[T], error) {
	core, err := q.core.filteredUpdateFor(schema, table, unwrapAssigns(fields))
	return Mutation[T]{core: core}, err
}

// Filtered writes accept only a table and WHERE. Dropping a join or limit
// could widen a write. Use an explicit mutation for more complex shapes.
func (q Select[T]) FilteredUpdate(fields ...Assignment[T]) (Mutation[T], error) {
	core, err := q.core.filteredUpdate(unwrapAssigns(fields))
	return Mutation[T]{core: core}, err
}
func (q Select[T]) FilteredDelete() (Mutation[T], error) {
	core, err := q.core.filteredDelete()
	return Mutation[T]{core: core}, err
}

//go:noinline
func (q selectCore) batchScope() (limit int, err error) {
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

// BatchScope separates a relation's total limit from the per-page limit.
// Only joins to a referenced parent preserve the base row's uniqueness.
func (q Select[T]) BatchScope() (int, error) { return q.core.batchScope() }

// BatchBound compares a non-null cursor against the batch query's order.
// The predicate can also be applied to the unordered write target.
func (q Select[T]) BatchBound(values []any, before, inclusive bool) Predicate[T] {
	return Predicate[T]{core: batchBound(q.core.order, values, before, inclusive)}
}

func batchBound(order []orderCore, values []any, before, inclusive bool) predCore {
	if len(order) == 0 || len(order) != len(values) {
		return invalidPredCore(errors.New("arel: batch bound must match the order"))
	}
	uniform := true
	for _, o := range order {
		if o.write == nil || o.nulls != "" {
			return invalidPredCore(errors.New("arel: invalid batch order"))
		}
		uniform = uniform && o.dir == order[0].dir
	}
	// A row comparison lets a composite index seek directly to the boundary.
	if uniform && len(order) > 1 {
		fields, params := make([]node, len(order)), make([]node, len(order))
		for i, o := range order {
			fields[i], params[i] = o.write, value(values[i])
		}
		op := boundOperator(order[0], before, inclusive)
		row := comparison(listNode(fields), op, listNode(params))
		// SQLite may scan the whole index for a tuple with explicit
		// collations. Give it a redundant seek on the leading column.
		prefix := comparison(fields[0], boundOperator(order[0], before, true), params[0])
		return predCore{write: func(c *compiler, s string) {
			row(c, s)
			if c.dialect == SQLite {
				c.WriteString(" AND ")
				prefix(c, s)
			}
		}}
	}
	// Mixed directions need a > x OR (a = x AND b < y). Reuse the
	// same parameter for both comparisons with x.
	var tail node
	for i := len(order) - 1; i >= 0; i-- {
		field, param := order[i].write, value(values[i])
		op := boundOperator(order[i], before, tail == nil && inclusive)
		cmp := comparison(field, op, param)
		if tail != nil {
			cmp = combineNode(cmp, " OR ", combineNode(comparison(field, " = ", param), " AND ", tail))
		}
		tail = cmp
	}
	return predCore{write: tail}
}

func boundOperator(order orderCore, before, inclusive bool) string {
	if (order.dir == " DESC") != before {
		if inclusive {
			return " <= "
		}
		return " < "
	}
	if inclusive {
		return " >= "
	}
	return " > "
}

// WithoutOffset clears the initial skip when advancing a keyset cursor.
func (q Select[T]) WithoutOffset() Select[T] { q.core.offset = nil; return q }

//go:noinline
func (q selectCore) batchTarget(ranges bool) (selectCore, error) {
	if ranges && q.lock != "" {
		return selectCore{}, errors.New("arel: use exact batch keys with row locks")
	}
	q.limit, q.offset, q.order = nil, nil, nil
	q.lock, q.wait = "", ""
	return q, nil
}

// BatchTarget retains the original filters and projection. Pagination and
// ordering belong to the key query. A range cannot represent holes left by
// SKIP LOCKED, and probing an endpoint must not lock rows outside a page.
func (q Select[T]) BatchTarget(ranges bool) (Select[T], error) {
	core, err := q.core.batchTarget(ranges)
	return Select[T]{core: core}, err
}

// BatchEndpoint can probe a full page with a single key. An initial offset
// also needs a lower bound, so that page must read the selected keys.
func (q Select[T]) BatchEndpoint(size int) (Select[T], bool) {
	if size < 1 || (q.core.offset != nil && *q.core.offset != 0) {
		return q, false
	}
	return q.Limit(1).Offset(size - 1), true
}

func statementTimestampNode(c *compiler, _ string) {
	if c.dialect == SQLite {
		c.WriteString("CURRENT_TIMESTAMP")
	} else {
		c.WriteString("statement_timestamp()")
	}
}

// StatementTimestamp is stable across every row and column of a single write.
func StatementTimestamp[T any]() Expr[T, time.Time] {
	return Expr[T, time.Time]{write: statementTimestampNode}
}

//go:noinline
func calendarDateNode(v node) node {
	return func(c *compiler, s string) {
		if c.dialect == SQLite {
			c.WriteString("date(")
			v.render(c, s)
			c.WriteByte(')')
		} else {
			c.WriteString("CAST(")
			v.render(c, s)
			c.WriteString(" AS date)")
		}
	}
}

// CalendarDate projects a clock expression to a native calendar date.
func CalendarDate[T any](v Expr[T, time.Time]) Expr[T, time.Time] {
	return Expr[T, time.Time]{literal: dateLiteral, write: calendarDateNode(v.write)}
}

//go:noinline
func timestampValueNode(at time.Time) node {
	return func(c *compiler, _ string) { c.bind(at) }
}

// TimestampValue leaves the destination column to determine the SQL type.
func TimestampValue[T any](at time.Time) Expr[T, time.Time] {
	return Expr[T, time.Time]{write: timestampValueNode(at)}
}

//go:noinline
func (q selectCore) groupedWriteScope(primary, collations []string) (selectCore, error) {
	if q.from.name == "" || q.from.function || q.derived != nil || q.alias != "" ||
		q.lock != "" || q.wait != "" || len(q.ctes) != 0 || q.distinct || len(q.distinctOn) != 0 ||
		len(q.filters)+len(q.having) == 0 || len(primary) == 0 || len(q.projects) != 0 {
		return selectCore{}, errors.New("arel: grouped write requires a filtered base table with a primary key")
	}
	keys := make([]node, len(primary))
	q.projects = make([]node, len(primary))
	for i, name := range primary {
		if name == "" || !slices.ContainsFunc(q.group, func(term groupTerm) bool { return term.column == name }) {
			return selectCore{}, errors.New("arel: grouped write requires grouping by every primary key column")
		}
		key := columnNode(name)
		if i < len(collations) && collations[i] != "" {
			// A SQLite column can group two different primary keys together.
			// Project NULL for an ambiguous group so it keeps its page slot
			// without allowing SQLite to choose an arbitrary row to mutate.
			key = sqliteCollateNode(key, collations[i])
			distinct := comparison(aggregateNode("COUNT", distinctArg(key)), " = ", value(int64(1)))
			q.projects[i] = caseFinishNode([]node{caseWhen(distinct, key)}, nil)
		} else {
			q.projects[i] = key
		}
		keys[i] = key
	}
	// A key selected before a lock wait can belong to a different owner
	// by the time PostgreSQL rechecks the target row. Retain direct
	// equalities on the write itself. Keep joins and page selection inside.
	filters := make([]predCore, 1, 1+len(q.filters))
	filters[0] = keyMembershipPred(keys, q)
	recheck := func(a assignCore, match node) {
		if match != nil && !slices.Contains(primary, a.name) {
			filters = append(filters, predCore{write: match})
		}
	}
	for _, p := range q.filters {
		if p.eachEquality != nil {
			p.eachEquality(recheck)
		}
	}
	out := selectCore{from: source{schema: q.from.schema, name: q.from.name}, filters: filters}
	return out, nil
}

// GroupedWriteScope turns a filtered group into a plain table filtered by
// membership in its key projection. The caller supplies the table's complete
// primary key and any SQLite index collations from the inspected schema.
func (q Select[T]) GroupedWriteScope(primary, collations []string) (Select[T], error) {
	core, err := q.core.groupedWriteScope(primary, collations)
	return Select[T]{core: core}, err
}
