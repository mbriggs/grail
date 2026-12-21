package arel

import "github.com/mbriggs/grail/internal/sqlcore/ast"

// A supplied but empty value must never look like an omitted operand.
func operand[T, V any](v Value[T, V]) ast.Node {
	return ast.Read(requiredExpr(v)).Write
}

func requiredExpr[T, V any](v Value[T, V]) Expr[T, V] {
	if v != nil {
		if e := v.Expr(); ast.Read(e).Write != nil {
			return e
		}
	}
	return expression[T, V](ast.MissingOperand)
}

// Term is an expression in the current row scope. Project can mix value types.
type Term[T any] interface{ term(*T) ast.Node }

type rawTerm[T any] struct{ write ast.Node }

func (r rawTerm[T]) term(*T) ast.Node { return r.write }

// Value preserves the result type through composition.
type Value[T, V any] interface {
	Term[T]
	Expr() Expr[T, V]
}

// Expr represents a SQL expression with result type V in row scope T.
type Expr[T, V any] ast.Handle[ast.Expression[V]]

func expression[T, V any](node ast.Node) Expr[T, V] {
	return ast.Wrap[Expr[T, V]](ast.Expression[V]{Write: node})
}

func (e Expr[T, V]) param(v V) ast.Node {
	if ast.Read(e).Literal != nil {
		return ast.Read(e).Literal(v)
	}
	return ast.Value(v)
}

func (e Expr[T, V]) inherit(result Expr[T, V]) Expr[T, V] {
	result.edit().Literal = ast.Read(e).Literal
	return result
}

func (e Expr[T, V]) term(*T) ast.Node     { return ast.Read(e).Write }
func (e Expr[T, V]) Expr() Expr[T, V]     { return e }
func (p Predicate[T]) term(*T) ast.Node   { return ast.Read(p).Write }
func (col Column[T, V]) term(*T) ast.Node { return ast.ColumnNode(string(col)) }

func (col Column[T, V]) Expr() Expr[T, V] {
	return ast.Wrap[Expr[T, V]](ast.Expression[V]{Write: ast.ColumnNode(string(col)), Local: true})
}

// Ref makes an explicitly qualified reference in another row scope, for
// example a joined column or the outer column of a correlated subquery.
func Ref[T, R, V any](alias string, f Field[R, V]) Expr[T, V] {
	if f == nil {
		return expression[T, V](ast.MissingOperand)
	}
	return ast.Wrap[Expr[T, V]](ast.Expression[V]{Literal: f.literalEncoder(), Write: ast.RefNode(alias, f.Name())})
}

// Bind adds a typed parameter for use outside column comparisons. CASE and
// standalone projections otherwise infer text for unknown parameters.
func Bind[T, V any](v V) Expr[T, V] {
	return ast.Wrap[Expr[T, V]](ast.Expression[V]{Write: ast.BindNode(v), Local: true})
}

// Raw interleaves trusted SQL fragments and bind parameters. Supply one more
// fragment than values. SQL text is never searched for placeholder characters.
func Raw[T, V any](parts []string, args ...any) Expr[T, V] {
	return expression[T, V](ast.RawNode(parts, args))
}

func nodes[T any](ts []Term[T]) []ast.Node {
	out := make([]ast.Node, len(ts))
	for i, t := range ts {
		if t != nil {
			out[i] = t.term(nil)
		}
	}
	return out
}

func (e Expr[T, V]) As(name string) Term[T] {
	return rawTerm[T]{ast.AliasNode(ast.Read(e).Write, name)}
}

func (col Column[T, V]) As(name string) Term[T] {
	return rawTerm[T]{ast.AliasNode(ast.ColumnNode(string(col)), name)}
}

func (p Predicate[T]) As(name string) Term[T] {
	return rawTerm[T]{ast.AliasNode(ast.Read(p).Write, name)}
}

func (e Expr[T, V]) Asc() Order[T] {
	return ast.Wrap[Order[T]](ast.OrderCore{Write: ast.Read(e).Write, Dir: " ASC"})
}

func (e Expr[T, V]) Desc() Order[T] {
	return ast.Wrap[Order[T]](ast.OrderCore{Write: ast.Read(e).Write, Dir: " DESC"})
}

func (o Order[T]) NullsFirst() Order[T] { o.edit().Nulls = " NULLS FIRST"; return o }
func (o Order[T]) NullsLast() Order[T]  { o.edit().Nulls = " NULLS LAST"; return o }

func (e Expr[T, V]) compare(op string, rhs ast.Node) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.PredCore{Write: ast.Comparison(ast.Read(e).Write, op, rhs), Local: ast.Read(e).Local})
}

func (e Expr[T, V]) compareExpr(op string, v Value[T, V]) Predicate[T] {
	right := requiredExpr(v)
	e.edit().Local = ast.Read(e).Local && ast.Read(right).Local
	return e.compare(op, ast.Read(right).Write)
}

func (e Expr[T, V]) Eq(v V) Predicate[T]                { return e.compare(" = ", e.param(v)) }
func (e Expr[T, V]) Ne(v V) Predicate[T]                { return e.compare(" <> ", e.param(v)) }
func (e Expr[T, V]) Gt(v V) Predicate[T]                { return e.compare(" > ", e.param(v)) }
func (e Expr[T, V]) Gte(v V) Predicate[T]               { return e.compare(" >= ", e.param(v)) }
func (e Expr[T, V]) Lt(v V) Predicate[T]                { return e.compare(" < ", e.param(v)) }
func (e Expr[T, V]) Lte(v V) Predicate[T]               { return e.compare(" <= ", e.param(v)) }
func (e Expr[T, V]) EqExpr(v Value[T, V]) Predicate[T]  { return e.compareExpr(" = ", v) }
func (e Expr[T, V]) NeExpr(v Value[T, V]) Predicate[T]  { return e.compareExpr(" <> ", v) }
func (e Expr[T, V]) GtExpr(v Value[T, V]) Predicate[T]  { return e.compareExpr(" > ", v) }
func (e Expr[T, V]) GteExpr(v Value[T, V]) Predicate[T] { return e.compareExpr(" >= ", v) }
func (e Expr[T, V]) LtExpr(v Value[T, V]) Predicate[T]  { return e.compareExpr(" < ", v) }
func (e Expr[T, V]) LteExpr(v Value[T, V]) Predicate[T] { return e.compareExpr(" <= ", v) }
func (e Expr[T, V]) IsNull() Predicate[T]               { return e.compare(" IS NULL", nil) }
func (e Expr[T, V]) IsNotNull() Predicate[T]            { return e.compare(" IS NOT NULL", nil) }

func (col Column[T, V]) IsDistinctFrom(v V) Predicate[T] {
	return col.compare(" IS DISTINCT FROM ", ast.Value(v))
}

func (col Column[T, V]) IsNotDistinctFrom(v V) Predicate[T] {
	return col.compare(" IS NOT DISTINCT FROM ", ast.Value(v))
}

func (e Expr[T, V]) binary(op string, v ast.Node) Expr[T, V] {
	return expression[T, V](ast.BinaryExpression(ast.Read(e).Write, op, v))
}

func (e Expr[T, V]) Add(v V) Expr[T, V]               { return e.binary(" + ", ast.Value(v)) }
func (e Expr[T, V]) Sub(v V) Expr[T, V]               { return e.binary(" - ", ast.Value(v)) }
func (e Expr[T, V]) Mul(v V) Expr[T, V]               { return e.binary(" * ", ast.Value(v)) }
func (e Expr[T, V]) Div(v V) Expr[T, V]               { return e.binary(" / ", ast.Value(v)) }
func (e Expr[T, V]) AddExpr(v Value[T, V]) Expr[T, V] { return e.binary(" + ", operand(v)) }
func (e Expr[T, V]) SubExpr(v Value[T, V]) Expr[T, V] { return e.binary(" - ", operand(v)) }
func (e Expr[T, V]) MulExpr(v Value[T, V]) Expr[T, V] { return e.binary(" * ", operand(v)) }
func (e Expr[T, V]) DivExpr(v Value[T, V]) Expr[T, V] { return e.binary(" / ", operand(v)) }

func (e Expr[T, V]) Coalesce(v Value[T, V]) Expr[T, V] {
	other := requiredExpr(v)
	// As with CASE, a timestamp fallback makes the result a mixed type.
	if ast.Read(other).Literal == nil {
		e.edit().Literal = nil
	}
	return ast.Wrap[Expr[T, V]](ast.Expression[V]{Literal: ast.Read(e).Literal, Write: ast.CoalesceNode(ast.Read(e).Write, ast.Read(other).Write)})
}

func (col Column[T, V]) Coalesce(v Value[T, V]) Expr[T, V] {
	return expression[T, V](ast.CoalesceNode(ast.ColumnNode(string(col)), operand(v)))
}

func (col Text[T]) Lower() Expr[T, string] {
	return expression[T, string](ast.CallNode("", "lower", []ast.Node{ast.ColumnNode(string(col.Column))}))
}

func (col Text[T]) Upper() Expr[T, string] {
	return expression[T, string](ast.CallNode("", "upper", []ast.Node{ast.ColumnNode(string(col.Column))}))
}

func (col Text[T]) Concat(v string) Expr[T, string] {
	return expression[T, string](ast.BinaryExpression(ast.ColumnNode(string(col.Column)), " || ", ast.Value(v)))
}

func (col Text[T]) Matches(pattern string) Predicate[T] {
	return col.compare(" ~ ", ast.Value(pattern))
}

func (col Text[T]) MatchesFold(pattern string) Predicate[T] {
	return col.compare(" ~* ", ast.Value(pattern))
}

func (e Expr[T, V]) Like(pattern string) Predicate[T] { return e.compare(" LIKE ", ast.Value(pattern)) }

func (e Expr[T, V]) ILike(pattern string) Predicate[T] {
	return e.compare(" ILIKE ", ast.Value(pattern))
}

func (e Expr[T, V]) Matches(pattern string) Predicate[T] { return e.compare(" ~ ", ast.Value(pattern)) }

func (e Expr[T, V]) MatchesFold(pattern string) Predicate[T] {
	return e.compare(" ~* ", ast.Value(pattern))
}

func (e Expr[T, V]) IsDistinctFromExpr(v Value[T, V]) Predicate[T] {
	return e.compareExpr(" IS DISTINCT FROM ", v)
}

func (e Expr[T, V]) IsNotDistinctFromExpr(v Value[T, V]) Predicate[T] {
	return e.compareExpr(" IS NOT DISTINCT FROM ", v)
}

func (e Expr[T, V]) IsDistinctFrom(v V) Predicate[T] {
	return e.compare(" IS DISTINCT FROM ", e.param(v))
}

func (e Expr[T, V]) IsNotDistinctFrom(v V) Predicate[T] {
	return e.compare(" IS NOT DISTINCT FROM ", e.param(v))
}

func (x *Order[T]) edit() *ast.OrderCore       { return (*ast.Handle[ast.OrderCore])(x).Edit() }
func (x *Expr[T, V]) edit() *ast.Expression[V] { return (*ast.Handle[ast.Expression[V]])(x).Edit() }
