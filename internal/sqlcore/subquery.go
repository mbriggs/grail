package sqlcore

func Derived[T any](src Scope[T], alias string) Select[T] {
	return Select[T]{core: selectCore{alias: alias, derived: scopeCore(src).appendSQL}}
}

//go:noinline
func existsPred(q selectCore) predCore {
	return predCore{write: func(c *compiler, _ string) { q.appendExists(c) }}
}

func (q selectCore) appendExists(c *compiler) {
	c.writeString("EXISTS (")
	q.appendCardinalityRows(c)
	c.writeByte(')')
}

func Exists[T, R any](src Scope[R]) Predicate[T] {
	return Predicate[T]{core: existsPred(scopeCore(src))}
}

//go:noinline
func scalarNode(p projectedQuery) node {
	return func(c *compiler, _ string) { c.writeByte('('); p.write(c); c.writeByte(')') }
}

func Scalar[T, V any](p Projection[V]) Expr[T, V] {
	return Expr[T, V]{write: scalarNode(p.projectedQuery), literal: p.literal}
}
func (col Column[T, V]) NotInQuery(p Projection[V]) Predicate[T] { return col.InQuery(p).Not() }
