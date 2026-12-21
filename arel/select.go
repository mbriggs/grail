package arel

import (
	"slices"

	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// Select is an immutable SELECT. Branches share only read-only data.
type Select[T any] ast.Handle[ast.SelectCore]

func From[T any](schema, name string) Select[T] {
	return ast.Wrap[Select[T]](ast.SelectCore{From: ast.TableSource(schema, name)})
}

// FromView builds a read-only source. Filtered writes derived from it
// fail even when the database would allow an update through the view.
func FromView[T any](schema, name string) Select[T] {
	q := From[T](schema, name)
	q.edit().From.ReadOnly = true
	return q
}

func Function[T any](schema, name string, args ...Argument) Select[T] {
	return ast.Wrap[Select[T]](ast.SelectCore{From: ast.Source{Schema: schema, Name: name, Function: true, Arguments: ast.ReadAll(args)}})
}

func (q Select[T]) As(alias string) Select[T] { q.edit().Alias = alias; return q }

// None adds a permanent false predicate. The SQL remains correct inside
// joins and subqueries even when the outer query must still execute.
func (q Select[T]) None() Select[T] { *q.edit() = ast.Read(q).MarkNone(); return q }

func (q Select[T]) Where(p ...Predicate[T]) Select[T] {
	q.edit().Filters = append(slices.Clip(ast.Read(q).Filters), ast.ReadAll(p)...)
	return q
}

func (q Select[T]) Order(o ...Order[T]) Select[T] {
	q.edit().Order = append(slices.Clip(ast.Read(q).Order), ast.ReadAll(o)...)
	return q
}

func (q Select[T]) Limit(n int) Select[T]  { q.edit().Limit = &n; return q }
func (q Select[T]) Offset(n int) Select[T] { q.edit().Offset = &n; return q }

func (q Select[T]) Join(j Join[T]) Select[T] {
	q.edit().Joins = append(slices.Clip(ast.Read(q).Joins), ast.Read(j))
	return q
}

// BuildCount counts rows after pagination, discarding irrelevant ordering.
func (q Select[T]) BuildCount() (string, []any, error) {
	return ast.Read(q).BuildCountFor(PostgreSQL)
}

func (q Select[T]) BuildCountFor(d Dialect) (string, []any, error) {
	return ast.Read(q).BuildCountFor(d)
}

// Project replaces the select list. With no arguments it restores the default.
func (q Select[T]) Project(items ...Term[T]) Select[T] {
	q.edit().Projects = nodes(items)
	q.edit().FullRecord = false
	return q
}

func (q Select[T]) Distinct() Select[T] {
	q.edit().Distinct = true
	q.edit().DistinctOn = nil
	return q
}

func (q Select[T]) DistinctOn(items ...Term[T]) Select[T] {
	q.edit().Distinct = false
	q.edit().DistinctOn = nodes(items)
	return q
}

func (q Select[T]) GroupBy(items ...Term[T]) Select[T] {
	q.edit().Group = slices.Clip(ast.Read(q).Group)
	for _, item := range items {
		var term ast.GroupTerm
		if item != nil {
			term.Write = item.term(nil)
		}
		if col, ok := item.(Target[T]); ok {
			term.Column = col.target(nil)
		}
		q.edit().Group = append(q.edit().Group, term)
	}
	return q
}

func (q Select[T]) Having(p ...Predicate[T]) Select[T] {
	q.edit().Having = append(slices.Clip(ast.Read(q).Having), ast.ReadAll(p)...)
	return q
}

func (q Select[T]) ForUpdate() Select[T]      { q.edit().Lock = " FOR UPDATE"; return q }
func (q Select[T]) ForShare() Select[T]       { q.edit().Lock = " FOR SHARE"; return q }
func (q Select[T]) ForKeyShare() Select[T]    { q.edit().Lock = " FOR KEY SHARE"; return q }
func (q Select[T]) ForNoKeyUpdate() Select[T] { q.edit().Lock = " FOR NO KEY UPDATE"; return q }

// LockOf restricts the chosen row lock to named sources in this SELECT.
// Use the alias for an aliased table. A later call replaces the list.
func (q Select[T]) LockOf(name string, more ...string) Select[T] {
	if ast.Read(q).Lock == "" {
		//grail:panic preserve the constructor contract for invalid API usage
		panic("arel: choose a row lock before LockOf")
	}
	q.edit().LockOf = append([]string{name}, more...)
	return q
}

func (q Select[T]) NoWait() Select[T] { *q.edit() = ast.Read(q).WaitForLock(" NOWAIT"); return q }

func (q Select[T]) SkipLocked() Select[T] {
	*q.edit() = ast.Read(q).WaitForLock(" SKIP LOCKED")
	return q
}

func (x *Select[T]) edit() *ast.SelectCore { return (*ast.Handle[ast.SelectCore])(x).Edit() }
