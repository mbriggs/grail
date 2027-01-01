package ast

import (
	"fmt"
	"regexp"
)

// RangeBoundNode requires PostgreSQL range semantics.
// SQLite functions with the same names silently convert text case.
//
//go:noinline
func RangeBoundNode(name, col string) Node {
	fn := CallNode("", name, []Node{ColumnNode(col)})
	return func(c *Compiler, s string) {
		c.postgresOnly("range bounds")
		fn(c, s)
	}
}

// The name of a configuration, as PostgreSQL writes it. Refusing other spellings also keeps
// them from filling the connection's cache of statements.
var configName = regexp.MustCompile(`^[a-z_][a-z0-9_]*(\.[a-z_][a-z0-9_]*)?$`)

//go:noinline
func TextSearchPred(col, config, query string) PredCore {
	// A literal, because PostgreSQL can't match a parameter to an index on the same expression.
	cfg, search := func(c *Compiler) { c.literal(config); c.writeString("::regconfig, ") }, Value(query)
	return PredCore{Local: true, Write: func(c *Compiler, s string) {
		c.postgresOnly("text search")
		if c.err == nil && !configName.MatchString(config) {
			c.err = fmt.Errorf("arel: %q isn't the name of a text search configuration, such as english", config)
			return
		}
		c.writeString("to_tsvector(")
		cfg(c)
		c.qualified(s, col)
		c.writeString(") @@ websearch_to_tsquery(")
		cfg(c)
		search(c, "")
		c.writeByte(')')
	}}
}

func TsvectorMatchPred(col, function, config, query string) PredCore {
	cfg, search := Value(config), Value(query)
	return PredCore{Local: true, Write: Comparison(ColumnNode(col), " @@ ", func(c *Compiler, _ string) {
		c.writeString(function + "(")
		cfg(c, "")
		c.writeString("::text::regconfig, ")
		search(c, "")
		c.writeByte(')')
	})}
}

func CurrentTimestampNode(c *Compiler, _ string) { c.writeString("CURRENT_TIMESTAMP") }

func IntervalZero(c *Compiler, _ string) { c.writeString("INTERVAL '0'") }

//go:noinline
func IntervalAggregate(name string, arg Node) Node {
	agg := AggregateNode(name, arg)
	return func(c *Compiler, s string) {
		c.postgresOnly("interval aggregate")
		agg(c, s)
	}
}
