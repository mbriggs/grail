package ast

//go:noinline
func ExistsPred(q SelectCore) PredCore {
	return PredCore{Write: func(c *Compiler, _ string) { q.appendExists(c) }}
}

func (q SelectCore) appendExists(c *Compiler) {
	c.writeString("EXISTS (")
	q.appendCardinalityRows(c)
	c.writeByte(')')
}

//go:noinline
func ScalarNode(p ProjectedQuery) Node {
	return func(c *Compiler, _ string) { c.writeByte('('); p.write(c); c.writeByte(')') }
}
