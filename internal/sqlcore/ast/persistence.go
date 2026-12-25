package ast

import (
	"errors"
	"strings"
)

var likeEscapes = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// EscapeLike quotes a literal for Like, including patterns on computed expressions.
func EscapeLike(value string) string { return likeEscapes.Replace(value) }

func ClockTimestampNode(c *Compiler, _ string) {
	c.postgresOnly("clock_timestamp()")
	c.writeString("clock_timestamp()")
}

func (q SelectCore) BuildExistsFor(d Dialect) (string, []any, error) {
	c := Compiler{dialect: d}
	c.writeString("SELECT ")
	q.appendExists(&c)
	return c.result()
}

func (q SelectCore) FilteredUpdateFor(schema, table string, fields []AssignCore) (MutationCore, error) {
	if q.From.Schema != schema || q.From.Name != table {
		return MutationCore{}, errors.New("update scope belongs to another table")
	}
	return q.FilteredUpdate(fields)
}

//go:noinline
func (q SelectCore) FilteredUpdate(fields []AssignCore) (MutationCore, error) {
	return q.filtered(MutationCore{Kind: "UPDATE", Table: q.From, Assignments: fields})
}

func (q SelectCore) FilteredDeleteFor(schema, table string) (MutationCore, error) {
	if q.From.Schema != schema || q.From.Name != table {
		return MutationCore{}, errors.New("delete scope belongs to another table")
	}
	return q.FilteredDelete()
}

//go:noinline
func (q SelectCore) FilteredDelete() (MutationCore, error) {
	return q.filtered(MutationCore{Kind: "DELETE FROM", Table: q.From})
}

func (q SelectCore) filtered(m MutationCore) (MutationCore, error) {
	if q.From.ReadOnly {
		return MutationCore{}, errors.New("arel: cannot write through a read-only view")
	}
	if !q.writeBase() || len(q.Filters) == 0 || len(q.Joins) > 0 || q.Grouped() || len(q.Order) > 0 || q.Limit != nil || q.Offset != nil {
		return MutationCore{}, errors.New("bulk write requires a table with only WHERE filters")
	}
	m.Filters = append(m.Filters, q.Filters...)
	return m, nil
}

func (q SelectCore) BatchScope() (limit int, err error) {
	if q.From.Name == "" || q.From.Function || q.Derived != nil || q.Grouped() || len(q.DistinctOn) > 0 {
		return 0, errors.New("arel: batching requires a base table")
	}
	for _, j := range q.Joins {
		if !j.parent {
			return 0, errors.New("arel: join may duplicate batch keys")
		}
	}
	if len(q.Order) != 0 {
		return 0, errors.New("arel: clear scoped order with Reorder and specify the batch cursor")
	}
	if q.Offset != nil && *q.Offset < 0 || q.Limit != nil && *q.Limit < 0 {
		return 0, errors.New("arel: negative pagination bound")
	}
	if q.Limit == nil {
		return -1, nil
	}
	return *q.Limit, nil
}

func BatchBound(order []OrderCore, values []any, before, inclusive bool) PredCore {
	if len(order) == 0 || len(order) != len(values) {
		return InvalidPredCore(errors.New("arel: batch bound must match the order"))
	}
	uniform := true
	for _, o := range order {
		if o.Write == nil || o.Nulls != "" {
			return InvalidPredCore(errors.New("arel: invalid batch order"))
		}
		uniform = uniform && o.Dir == order[0].Dir
	}
	// A row comparison lets a composite index seek directly to the boundary.
	if uniform && len(order) > 1 {
		fields, params := make([]Node, len(order)), make([]Node, len(order))
		for i, o := range order {
			fields[i], params[i] = o.Write, Value(values[i])
		}
		op := boundOperator(order[0], before, inclusive)
		row := Comparison(listNode(fields), op, listNode(params))
		// SQLite may scan the whole index for a tuple with explicit
		// collations. Give it a redundant seek on the leading column.
		prefix := Comparison(fields[0], boundOperator(order[0], before, true), params[0])
		return PredCore{Write: func(c *Compiler, s string) {
			row(c, s)
			if c.dialect == SQLite {
				c.writeString(" AND ")
				prefix(c, s)
			}
		}}
	}
	// Mixed directions need a > x OR (a = x AND b < y). Reuse the
	// same parameter for both comparisons with x.
	var tail Node
	for i := len(order) - 1; i >= 0; i-- {
		field, param := order[i].Write, Value(values[i])
		op := boundOperator(order[i], before, tail == nil && inclusive)
		cmp := Comparison(field, op, param)
		if tail != nil {
			cmp = combineNode(cmp, " OR ", combineNode(Comparison(field, " = ", param), " AND ", tail))
		}
		tail = cmp
	}
	return PredCore{Write: tail}
}

func boundOperator(order OrderCore, before, inclusive bool) string {
	if (order.Dir == " DESC") != before {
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

//go:noinline
func (q SelectCore) BatchTarget(ranges bool) (SelectCore, error) {
	if ranges && q.Lock != "" {
		return SelectCore{}, errors.New("arel: use exact batch keys with row locks")
	}
	q.Limit, q.Offset, q.Order = nil, nil, nil
	q.Lock, q.wait, q.LockOf = "", "", nil
	return q, nil
}

func StatementTimestampNode(c *Compiler, _ string) {
	if c.dialect == SQLite {
		c.writeString("CURRENT_TIMESTAMP")
	} else {
		c.writeString("statement_timestamp()")
	}
}

//go:noinline
func UTCTimestampNode(v Node) Node {
	return func(c *Compiler, s string) {
		c.postgresOnly("AT TIME ZONE")
		c.writeByte('(')
		v.render(c, s)
		c.writeString(" AT TIME ZONE 'UTC')")
	}
}

func CalendarDateNode(v Node) Node {
	return func(c *Compiler, s string) {
		if c.dialect == SQLite {
			c.writeString("date(")
			v.render(c, s)
			c.writeByte(')')
		} else {
			c.writeString("CAST(")
			v.render(c, s)
			c.writeString(" AS date)")
		}
	}
}

func (q SelectCore) GroupedWriteScope(primary, collations []string) (SelectCore, error) {
	if !q.writeBase() || len(q.Filters)+len(q.Having) == 0 || len(primary) == 0 {
		return SelectCore{}, errors.New("arel: grouped write requires a filtered base table with a primary key")
	}
	if !q.groupsBy(primary) {
		return SelectCore{}, errors.New("arel: grouped write requires grouping by every primary key column")
	}
	keys := make([]Node, len(primary))
	q.Projects = make([]Node, len(primary))
	for i, name := range primary {
		key := ColumnNode(name)
		if i < len(collations) && collations[i] != "" {
			// A SQLite column can group two different primary keys together.
			// Project NULL for an ambiguous group so it keeps its page slot
			// without allowing SQLite to choose an arbitrary row to mutate.
			key = SqliteCollateNode(key, collations[i])
			distinct := Comparison(AggregateNode("COUNT", DistinctArg(key)), " = ", Value(int64(1)))
			q.Projects[i] = CaseFinishNode([]Node{CaseWhen(distinct, key)}, nil)
		} else {
			q.Projects[i] = key
		}
		keys[i] = key
	}
	// A key selected before a lock wait can belong to a different owner
	// by the time PostgreSQL rechecks the target row. Retain base-row
	// comparisons on the write itself. Keep joins and page selection inside.
	filters := make([]PredCore, 1, 1+len(q.Filters))
	filters[0] = keyMembershipPred(keys, q)
	for _, p := range q.Filters {
		if match := p.rowFilter(); match != nil {
			filters = append(filters, PredCore{Write: match})
		}
	}
	out := SelectCore{From: q.From, Filters: filters}
	return out, nil
}

func (q SelectCore) writeBase() bool {
	return q.From.Name != "" && !q.From.Function && q.Derived == nil && q.Alias == "" &&
		q.Lock == "" && q.wait == "" && !q.Distinct && len(q.DistinctOn) == 0 && len(q.Projects) == 0
}
