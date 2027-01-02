package arel

import (
	"time"

	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// Plan carries an immutable select without pulling the entire expression
// and mutation API into every package that imports a generated record.
type Plan[T any] ast.Handle[ast.SelectCore]

// Scope is a select or a typed record collection.
type Scope[T any] interface{ Scope() Plan[T] }

// Query exposes the full select builder when a scope needs more than
// collection operations. The result preserves the scope's row type.
func Query[T any](src Scope[T]) Select[T] {
	return ast.Wrap[Select[T]](scopeCore(src))
}

func scopeCore[T any](src Scope[T]) ast.SelectCore {
	if src == nil {
		return ast.SelectCore{Derived: ast.MissingSource}
	}
	return ast.Read(src.Scope())
}

func (s Plan[T]) Scope() Plan[T]   { return s }
func (s Select[T]) Scope() Plan[T] { return Plan[T](s) }

// ColumnOf exposes a bare column for joins and expressions. Keep the field
// for comparisons and writes that encode SQLite dates as calendar days.
func ColumnOf[T, V any](field ScalarField[T, V]) Column[T, V] { return Column[T, V](field.Name()) }

// ScalarField is the part of a column needed for record operations.
type ScalarField[T, V any] interface {
	Field[T, V]
	Name() string
	FieldName(T) string
	Set(V) Assignment[T]
	SetPtr(*V) Assignment[T]
	Null() Assignment[T]
	Eq(V) Predicate[T]
	Ne(V) Predicate[T]
	IsNull() Predicate[T]
	IsNotNull() Predicate[T]
	In(...V) Predicate[T]
	NotIn(...V) Predicate[T]
	InQuery(Projection[V]) Predicate[T]
	SelectFrom(Scope[T]) Projection[V]

	Asc() Order[T]
	Desc() Order[T]
}

// OrderedField supports ordering comparisons and inclusive ranges.
type OrderedField[T, V any] interface {
	ScalarField[T, V]
	Gt(V) Predicate[T]
	Gte(V) Predicate[T]
	Lt(V) Predicate[T]
	Lte(V) Predicate[T]
	Between(V, V) Predicate[T]
}

// Numeric identifies a numeric column and the database's SUM and AVG types.
type Numeric[T, V, S, A any] interface {
	Target[T]
	numeric(*V, *S, *A)
}

// NumberField lets generated records update counters without exposing the
// entire expression builder on every numeric column.
type NumberField[T, V, S, A any] interface {
	OrderedField[T, V]
	Numeric[T, V, S, A]
}

type numberAttribute[T, V, S, A any] struct{ attribute[T, V] }

func (Number[T, V, S, A]) numeric(*V, *S, *A) {}

func (numberAttribute[T, V, S, A]) numeric(*V, *S, *A) {}

// BindNumber binds the input and aggregate types supplied by recordgen.
func BindNumber[T, V, S, A any](name string) NumberField[T, V, S, A] {
	return numberAttribute[T, V, S, A]{attribute[T, V](name)}
}

// NumberOf exposes arithmetic and aggregates on a numeric column.
func NumberOf[T, V, S, A any](n Numeric[T, V, S, A]) Number[T, V, S, A] {
	return NumericColumn[T, V, S, A](n.Name())
}

// StringField supports PostgreSQL text patterns.
type StringField[T any] interface {
	OrderedField[T, string]
	Like(string) Predicate[T]
	ILike(string) Predicate[T]
	// ContainsFold matches text anywhere in the column, whatever its case. It
	// takes % and _ literally, so it is safe for a search box. PostgreSQL
	// folds case by the database locale.
	ContainsFold(text string) Predicate[T]
	// Matches and MatchesFold compare with a regular expression. The second ignores case.
	Matches(pattern string) Predicate[T]
	MatchesFold(pattern string) Predicate[T]
	// Search finds words in the language of config, such as "english". It takes what a
	// person typed. Without an index on the same to_tsvector call, it reads every row.
	Search(config, query string) Predicate[T]
}

// SQLiteStringField supports SQLite text patterns.
type SQLiteStringField[T any] interface {
	OrderedField[T, string]
	Like(string) Predicate[T]
	Glob(string) Predicate[T]
	// ContainsFold matches text anywhere in the column, whatever its case. It
	// takes % and _ literally, so it is safe for a search box. SQLite
	// folds only ASCII letters.
	ContainsFold(text string) Predicate[T]
}

// Generated table columns bind their type parameter only to the result.
// The SQL construction is shared by all records with the same value type.
type attribute[T, V any] string

// BindField binds a scalar column to a generated row and value type.
func BindField[T, V any](name string) ScalarField[T, V] { return attribute[T, V](name) }

// BindOrdered binds a scalar with ordered comparisons.
func BindOrdered[T, V any](name string) OrderedField[T, V] { return attribute[T, V](name) }
func (attribute[T, V]) literalEncoder() func(V) ast.Node   { return nil }
func (c attribute[T, V]) target(*T) string                 { return string(c) }
func (c attribute[T, V]) Name() string                     { return string(c) }
func (c attribute[T, V]) FieldName(T) string               { return string(c) }

func (c attribute[T, V]) FieldType(V) {}

func (c attribute[T, V]) Eq(v V) Predicate[T]    { return Column[T, any](string(c)).Eq(v) }
func (c attribute[T, V]) Ne(v V) Predicate[T]    { return Predicate[T](Column[any, any](c).Ne(v)) }
func (c attribute[T, V]) In(v ...V) Predicate[T] { return fieldMembership[T](string(c), false, v) }

func (c attribute[T, V]) NotIn(v ...V) Predicate[T] {
	return fieldMembership[T](string(c), true, v)
}

func (c attribute[T, V]) IsNull() Predicate[T] { return Predicate[T](Column[any, any](c).IsNull()) }

func (c attribute[T, V]) IsNotNull() Predicate[T] {
	return Predicate[T](Column[any, any](c).IsNotNull())
}

func (c attribute[T, V]) Set(v V) Assignment[T] { return Column[T, any](string(c)).Set(v) }
func (c attribute[T, V]) Null() Assignment[T]   { return Column[T, any](string(c)).Set(nil) }

func (c attribute[T, V]) SetPtr(v *V) Assignment[T] {
	if v == nil {
		return c.Null()
	}
	return c.Set(*v)
}

func (c attribute[T, V]) Asc() Order[T]  { return Column[T, any](c).Asc() }
func (c attribute[T, V]) Desc() Order[T] { return Order[T](Column[any, any](c).Desc()) }

func (c attribute[T, V]) Lt(v V) Predicate[T] {
	return Predicate[T](Ordered[any, any]{Column[any, any](c)}.Lt(v))
}

func (c attribute[T, V]) Lte(v V) Predicate[T] {
	return Predicate[T](Ordered[any, any]{Column[any, any](c)}.Lte(v))
}

func (c attribute[T, V]) Gt(v V) Predicate[T] {
	return Predicate[T](Ordered[any, any]{Column[any, any](c)}.Gt(v))
}

func (c attribute[T, V]) Gte(v V) Predicate[T] {
	return Predicate[T](Ordered[any, any]{Column[any, any](c)}.Gte(v))
}

func (c attribute[T, V]) Between(a, b V) Predicate[T] {
	return Predicate[T](Ordered[any, any]{Column[any, any](c)}.Between(a, b))
}

func (c attribute[T, V]) InQuery(p Projection[V]) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.InQueryPred(ast.ColumnNode(string(c)), ast.Read(p).Query))
}

func (c attribute[T, V]) SelectFrom(src Scope[T]) Projection[V] {
	return ast.Wrap[Projection[V]](ast.Projection[V]{Query: ast.SelectColumnFrom(scopeCore(src), ast.ColumnNode(string(c)))})
}

func fieldMembership[T, V any](name string, negated bool, vs []V) Predicate[T] {
	params := make([]ast.Node, len(vs))
	for i, v := range vs {
		params[i] = ast.Value(v)
	}
	p := ast.InParamsPred(ast.ColumnNode(name), negated, params)
	p.Local = true
	return ast.Wrap[Predicate[T]](p)
}

type stringAttribute[T any] struct{ attribute[T, string] }

// BindText binds a PostgreSQL text column.
func BindText[T any](name string) StringField[T] {
	return stringAttribute[T]{attribute[T, string](name)}
}

func (c stringAttribute[T]) Like(s string) Predicate[T] {
	return Predicate[T](Column[any, any](c.Name()).compare(" LIKE ", ast.Value(s)))
}

func (c stringAttribute[T]) Matches(pattern string) Predicate[T] {
	return Predicate[T](TextColumn[any](c.Name()).Matches(pattern))
}

func (c stringAttribute[T]) MatchesFold(pattern string) Predicate[T] {
	return Predicate[T](TextColumn[any](c.Name()).MatchesFold(pattern))
}

func (c stringAttribute[T]) Search(config, query string) Predicate[T] {
	return Predicate[T](TextColumn[any](c.Name()).Search(config, query))
}

// Keep the full date expression builder out of every generated record's
// method set. Only the literals and assigned values need date encoding.
type calendar[T any] struct{ attribute[T, time.Time] }

// BindSQLiteDate binds a calendar day with SQLite literal encoding.
func BindSQLiteDate[T any](name string) OrderedField[T, time.Time] {
	return calendar[T]{attribute[T, time.Time](name)}
}

func (calendar[T]) literalEncoder() func(time.Time) ast.Node { return ast.DateLiteral }
func (d calendar[T]) date() sqliteDate[any]                  { return sqliteDateColumn[any](d.Name()) }

func (d calendar[T]) Set(at time.Time) Assignment[T] {
	return Assignment[T](d.date().Set(at))
}

func (d calendar[T]) SetPtr(at *time.Time) Assignment[T] {
	return Assignment[T](d.date().SetPtr(at))
}

func (d calendar[T]) Eq(at time.Time) Predicate[T]  { return Predicate[T](d.date().Eq(at)) }
func (d calendar[T]) Ne(at time.Time) Predicate[T]  { return Predicate[T](d.date().Ne(at)) }
func (d calendar[T]) Gt(at time.Time) Predicate[T]  { return Predicate[T](d.date().Gt(at)) }
func (d calendar[T]) Gte(at time.Time) Predicate[T] { return Predicate[T](d.date().Gte(at)) }
func (d calendar[T]) Lt(at time.Time) Predicate[T]  { return Predicate[T](d.date().Lt(at)) }
func (d calendar[T]) Lte(at time.Time) Predicate[T] { return Predicate[T](d.date().Lte(at)) }

func (d calendar[T]) Between(lo, hi time.Time) Predicate[T] {
	return Predicate[T](d.date().Between(lo, hi))
}

func (d calendar[T]) In(days ...time.Time) Predicate[T] { return Predicate[T](d.date().In(days...)) }

func (d calendar[T]) NotIn(days ...time.Time) Predicate[T] {
	return Predicate[T](d.date().NotIn(days...))
}

func (d calendar[T]) SelectFrom(src Scope[T]) Projection[time.Time] {
	return ast.Wrap[Projection[time.Time]](ast.Projection[time.Time]{Query: ast.SelectColumnFrom(scopeCore(src), ast.ColumnNode(d.Name())), Literal: ast.DateLiteral})
}

// BindSQLiteText binds a SQLite text column.
func BindSQLiteText[T any](name string) SQLiteStringField[T] {
	return sqliteText[T]{stringAttribute[T]{attribute[T, string](name)}}
}

type sqliteText[T any] struct{ stringAttribute[T] }

func (c sqliteText[T]) ContainsFold(text string) Predicate[T] {
	return c.Like("%" + EscapeLike(text) + "%")
}

func (c stringAttribute[T]) Glob(s string) Predicate[T] {
	return Predicate[T](Column[any, any](c.Name()).compare(" GLOB ", ast.Value(s)))
}

func (c stringAttribute[T]) ContainsFold(text string) Predicate[T] {
	return c.ILike("%" + EscapeLike(text) + "%")
}

func (c stringAttribute[T]) ILike(s string) Predicate[T] {
	return Predicate[T](Column[any, any](c.Name()).compare(" ILIKE ", ast.Value(s)))
}
