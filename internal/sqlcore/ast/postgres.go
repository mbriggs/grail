package ast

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

//go:noinline
func TextSearchPred(col, config, query string) PredCore {
	cfg, search := Value(config), Value(query)
	return PredCore{Local: true, Write: func(c *Compiler, s string) {
		c.postgresOnly("text search")
		c.writeString("to_tsvector(")
		cfg(c, "")
		c.writeString("::text::regconfig, ")
		c.qualified(s, col)
		c.writeString(") @@ websearch_to_tsquery(")
		cfg(c, "")
		c.writeString("::text::regconfig, ")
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
