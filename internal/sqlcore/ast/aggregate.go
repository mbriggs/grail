package ast

//go:noinline
func AggregateNode(name string, arg Node) Node {
	if arg == nil {
		return nil
	}
	return func(c *Compiler, s string) {
		c.aggregate(func() {
			c.writeString(name)
			c.writeByte('(')
			arg(c, s)
			c.writeByte(')')
		})
	}
}

func CountStarNode(c *Compiler, _ string) { c.aggregate(func() { c.writeString("COUNT(*)") }) }

//go:noinline
func DistinctArg(n Node) Node {
	if n == nil {
		return nil
	}
	return func(c *Compiler, s string) { c.writeString("DISTINCT "); n(c, s) }
}
