package ast

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
	"time"
)

// SQLiteArgument encodes a time. SQLite compares timestamps as text. Match CURRENT_TIMESTAMP at whole
// seconds and Rails at microseconds, retaining Go precision when needed.
// Apply the same encoding to writes, predicates and cursor boundaries.
func SQLiteArgument(value any) any {
	var at time.Time
	switch v := value.(type) {
	case time.Time:
		at = v
	case *time.Time:
		if v == nil {
			return nil
		}
		at = *v
	case sql.NullTime:
		if !v.Valid {
			return nil
		}
		at = v.Time
	case sql.Null[time.Time]:
		if !v.Valid {
			return nil
		}
		at = v.V
	case sql.NamedArg:
		v.Value = SQLiteArgument(v.Value)
		return v
	default:
		return lazily(value)
	}
	layout := time.DateTime
	if ns := at.Nanosecond(); ns%1000 != 0 {
		layout += ".000000000"
	} else if ns != 0 {
		layout += ".000000"
	}
	return at.UTC().Format(layout)
}

// lazyArgument encodes a time from any other driver.Valuer, such as a *sql.NullTime. It
// leaves the driver to ask when the statement runs, since some read the clock then.
type lazyArgument struct{ driver.Valuer }

func (l lazyArgument) Value() (driver.Value, error) {
	stored, err := l.Valuer.Value()
	if at, ok := stored.(time.Time); ok && err == nil {
		return SQLiteArgument(at), nil
	}
	return stored, err
}

func lazily(value any) any {
	valuer, ok := value.(driver.Valuer)
	if _, lazy := value.(lazyArgument); !ok || lazy {
		return value
	}
	if v := reflect.ValueOf(value); v.Kind() == reflect.Pointer && v.IsNil() {
		return value
	}
	return lazyArgument{valuer}
}

//go:noinline
func FkEqualPred(parent, child Node) PredCore {
	return PredCore{Write: func(c *Compiler, s string) {
		parent.render(c, s)
		c.foreignKeyOperator()
		child.render(c, s)
	}}
}

func (c *Compiler) foreignKeyOperator() {
	c.writeString(" = ")
	if c.dialect == SQLite {
		c.writeByte('+')
	}
}

func (q SelectCore) JoinParent(table, src string, keys, foreign []string) (SelectCore, string) {
	if table == "" || len(keys) == 0 || len(keys) != len(foreign) {
		q.Filters = append(slices.Clip(q.Filters), InvalidPredCore(errors.New("arel: incomplete parent key")))
		return q, ""
	}
	alias := q.freeAlias(SQLite, "_grail_parent", src)
	conds := make([]PredCore, len(keys))
	for i, col := range keys {
		conds[i] = FkEqualPred(KeyNode(alias, col), KeyNode(src, foreign[i]))
	}
	j := JoinOnCore(SelectCore{From: TableSource("", table)}, alias, conds)
	j.parent = true
	q.Joins = append(q.Joins[:len(q.Joins):len(q.Joins)], j)
	return q, alias
}

func ReferencesPred(table string, keys, foreign []string, args []Argument) PredCore {
	if table == "" || len(keys) == 0 || len(keys) != len(foreign) || len(keys) != len(args) {
		return InvalidPredCore(errors.New("arel: incomplete parent key"))
	}
	keys, foreign = slices.Clone(keys), slices.Clone(foreign)
	p := PredCore{Write: parentReference(table, keys, foreign, args)}
	p.eachEquality = func(yield func(AssignCore)) bool {
		for i, col := range foreign {
			yield(AssignCore{Name: col, Value: args[i].value})
		}
		return true
	}
	return p
}

//go:noinline
func parentReference(table string, keys, foreign []string, args []Argument) Node {
	return func(c *Compiler, outer string) {
		if outer == "" {
			c.err = errors.New("arel: missing child source")
			return
		}
		alias := "_grail_parent"
		if c.dialect.sameAlias(alias, outer) {
			alias += "_"
		}
		c.writeString("EXISTS (SELECT 1 FROM ")
		c.ident(table)
		c.writeString(" AS ")
		c.ident(alias)
		c.writeString(" WHERE ")
		for i, col := range keys {
			if i > 0 {
				c.writeString(" AND ")
			}
			c.qualified(alias, col)
			c.writeString(" = ")
			args[i].bindOnce(c)
			c.writeString(" AND ")
			c.qualified(alias, col)
			c.foreignKeyOperator()
			c.qualified(outer, foreign[i])
		}
		c.writeByte(')')
	}
}

//go:noinline
func SqliteCollateNode(expr Node, name string) Node {
	return func(c *Compiler, s string) {
		c.sqliteOnly("SQLite COLLATE")
		c.writeByte('(')
		expr.render(c, s)
		c.writeString(" COLLATE ")
		c.ident(name)
		c.writeByte(')')
	}
}
