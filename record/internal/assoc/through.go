package assoc

import (
	"context"
	"fmt"
	"slices"

	"grail/arel"
)

// Through loads R for each T via intermediate rows M. Both scopes stay
// independent until execution so callers can branch a generated path.
type Through[T, M, R, D, Q any] struct {
	base                 Association[T, R, D, Q]
	middle               arel.Select[M]
	owner, local, remote []string
	reverse              bool
	targetTable          string
}

// NewThrough pairs the middle table's local columns with target columns in
// foreign key order. The base association matches owners against the middle.
func NewThrough[T, M, R, D, Q any](base Association[T, R, D, Q], middle arel.Select[M], alias string, owner, local, remote []string) Through[T, M, R, D, Q] {
	if len(owner) == 0 || len(owner) != len(base.columns) || len(local) == 0 || len(local) != len(remote) || alias == "" {
		panic("record.NewThrough: invalid join metadata")
	}
	base.source = alias
	return Through[T, M, R, D, Q]{base: base, middle: middle.As(alias), owner: slices.Clone(owner), local: slices.Clone(local), remote: slices.Clone(remote)}
}

// WithSource identifies which side of the second edge holds the foreign key.
func (p Through[T, M, R, D, Q]) WithSource(table string, reverse bool) Through[T, M, R, D, Q] {
	p.targetTable, p.reverse = table, reverse
	return p
}

func (p Through[T, M, R, D, Q]) WhereThrough(predicates ...arel.Predicate[M]) Through[T, M, R, D, Q] {
	p.middle = p.middle.Where(predicates...)
	return p
}
func (p Through[T, M, R, D, Q]) None() Through[T, M, R, D, Q] {
	p.base = p.base.None()
	return p
}
func (p Through[T, M, R, D, Q]) Where(predicates ...arel.Predicate[R]) Through[T, M, R, D, Q] {
	p.base = p.base.Where(predicates...)
	return p
}
func (p Through[T, M, R, D, Q]) Order(orders ...arel.Order[R]) Through[T, M, R, D, Q] {
	p.base = p.base.Order(orders...)
	return p
}

// InOrderOf ranks target rows.
func (p Through[T, M, R, D, Q]) InOrderOf(order arel.ValueOrder[R]) Through[T, M, R, D, Q] {
	p.base = p.base.InOrderOf(order)
	return p
}

// InOrderOfThrough ranks rows by a field on the intermediate record.
func (p Through[T, M, R, D, Q]) InOrderOfThrough(order arel.ValueOrder[M]) Through[T, M, R, D, Q] {
	if order != nil && order.ExcludesAll() {
		return p.None()
	}
	filters, orders := arel.ValueOrderClauses(order)
	return p.WhereThrough(filters...).OrderThrough(orders...)
}

// OrderThrough adds a sort key from the middle table in call order.
func (p Through[T, M, R, D, Q]) OrderThrough(orders ...arel.Order[M]) Through[T, M, R, D, Q] {
	for _, o := range orders {
		p.base = p.base.Order(arel.OrderFrom[R](p.base.source, o))
	}
	return p
}

func (p Through[T, M, R, D, Q]) Distinct() Through[T, M, R, D, Q] {
	p.base.target.Query = p.base.target.Query.Distinct()
	return p
}
func (p Through[T, M, R, D, Q]) Preload(nested ...Preloader[R, D]) Through[T, M, R, D, Q] {
	p.base = p.base.Preload(nested...)
	return p
}

func (p Through[T, M, R, D, Q]) joined() Association[T, R, D, Q] {
	join := arel.JoinOn[R](p.middle)
	for i, name := range p.local {
		link := arel.Ref[R](p.base.source, arel.Column[M, any](name))
		target := arel.Column[R, any](p.remote[i])
		parent, child := target.Expr(), link
		if p.reverse {
			parent, child = child, parent
		}
		join = join.And(arel.ForeignKeyEqual(parent, child))
	}
	p.base.target.Query = p.base.target.Query.Join(join)
	return p.base
}

// CountExpr preserves both scopes and counts repeated links unless Distinct is set.
func (p Through[T, M, R, D, Q]) CountExpr() arel.Expr[T, int64] {
	a := p.joined()
	return arel.AssociationCount[T](a.target.Query, a.source, p.owner, a.columns)
}

// Join exposes the scoped targets under alias. Include owner keys in the
// derived table so DISTINCT keeps targets shared by different owners.
func (p Through[T, M, R, D, Q]) Join(alias string) arel.Join[T] {
	q := p.joined().target.Query
	terms := []arel.Term[R]{arel.AllColumns[R]()}
	var on []arel.Predicate[T]
	for i, name := range p.owner {
		field := fmt.Sprintf("_grail_owner_%d", i)
		owner := arel.Column[T, any](name)
		link := arel.Ref[R](p.base.source, arel.Column[M, any](p.base.columns[i]))
		terms = append(terms, link.As(field))
		on = append(on, arel.ForeignKeyEqual(owner.Expr(), arel.Ref[T](alias, arel.Column[R, any](field))))
	}
	return arel.JoinOnAs(q.Project(terms...), alias, on...)
}

func (p Through[T, M, R, D, Q]) For(owner T) Q { return p.joined().For(owner) }
func (p Through[T, M, R, D, Q]) load(ctx context.Context, db D, owners []*T) error {
	return p.joined().load(ctx, db, owners)
}

// Links adds explicit middle-table writes to an unscoped path with two
// independent foreign keys. Applying a scope returns a read-only Through.
type Links[T, M, R, D, Q, E any] struct {
	Through[T, M, R, D, Q]
	create    func(context.Context, D, ...arel.Assignment[M]) (M, error)
	remove    func(context.Context, E, []arel.Predicate[M]) (int64, error)
	targetKey func(*R) []arel.Argument
}

func NewLinks[T, M, R, D, Q, E any](path Through[T, M, R, D, Q], targetKey func(*R) []arel.Argument, create func(context.Context, D, ...arel.Assignment[M]) (M, error), remove func(context.Context, E, []arel.Predicate[M]) (int64, error)) Links[T, M, R, D, Q, E] {
	return Links[T, M, R, D, Q, E]{path, create, remove, targetKey}
}

func (p Links[T, M, R, D, Q, E]) linkKeys(owner T, target R) ([]arel.Argument, []arel.Argument, error) {
	left, right := p.base.key(&owner), p.targetKey(&target)
	if len(left) == 0 || len(left) != len(p.base.columns) || len(right) == 0 || len(right) != len(p.local) {
		return nil, nil, fmt.Errorf("%s: complete owner and target keys required", p.base.name)
	}
	return left, right, nil
}

// CreateLink inserts a middle record for existing endpoints. The store
// enforces writable fields, timestamps and duplicate assignment checks.
func (p Links[T, M, R, D, Q, E]) CreateLink(ctx context.Context, db D, owner T, target R, fields ...arel.Assignment[M]) (M, error) {
	left, right, err := p.linkKeys(owner, target)
	if err != nil {
		var zero M
		return zero, err
	}
	fields = slices.Clip(fields)
	add := func(cols []string, key []arel.Argument) {
		for i, v := range key {
			fields = append(fields, arel.Column[M, any](cols[i]).SetExpr(arel.KeyValue[M](v)))
		}
	}
	add(p.base.columns, left)
	add(p.local, right)
	return p.create(ctx, db, fields...)
}

// DeleteLinks removes at most one matching link, using a native cardinality guard.
func (p Links[T, M, R, D, Q, E]) DeleteLinks(ctx context.Context, db E, owner T, target R) (int64, error) {
	left, right, err := p.linkKeys(owner, target)
	if err != nil {
		return 0, err
	}
	var filters []arel.Predicate[M]
	match := func(table string, keys, cols []string, args []arel.Argument) {
		if table != "" {
			filters = append(filters, arel.References[M](table, keys, cols, args))
			return
		}
		for i, v := range args {
			filters = append(filters, arel.Column[M, any](cols[i]).Expr().EqExpr(arel.KeyValue[M](v)))
		}
	}
	match(p.base.parent, p.owner, p.base.columns, left)
	match(p.targetTable, p.remote, p.local, right)
	return p.remove(ctx, db, filters)
}

func (p Through[T, M, R, D, Q]) Excluding(rows ...R) Through[T, M, R, D, Q] {
	p.base = p.base.Excluding(rows...)
	return p
}
func (p Through[T, M, R, D, Q]) ExcludingQuery(src arel.Source[R]) Through[T, M, R, D, Q] {
	p.base = p.base.ExcludingQuery(src)
	return p
}
