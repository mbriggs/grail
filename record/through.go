package record

import (
	"context"
	"fmt"
	"slices"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// Through loads R for each T via intermediate rows M. Both scopes stay
// independent until execution so callers can branch a generated path.
type Through[T, M, R any] struct {
	targetTable          string
	owner, local, remote []string
	middle               arel.Select[*M]
	base                 Association[T, R]
	reverse              bool
}

// NewThrough pairs the middle table's local columns with target columns in
// foreign key order. The base association matches owners against the middle.
func NewThrough[T, M, R any](base Association[T, R], middle Relation[M], alias string, owner, local, remote []string) Through[T, M, R] {
	if len(owner) == 0 || len(owner) != len(base.columns) || len(local) == 0 || len(local) != len(remote) || alias == "" {
		//grail:panic preserve the constructor contract for invalid API usage
		panic("record.NewThrough: invalid join metadata")
	}
	base.scope = new(scopeID)
	base.source = alias
	return Through[T, M, R]{base: base, middle: middle.query.As(alias), owner: slices.Clone(owner), local: slices.Clone(local), remote: slices.Clone(remote)}
}

// WithSource identifies which side of the second edge holds the foreign key.
func (p Through[T, M, R]) WithSource(table string, reverse bool) Through[T, M, R] {
	p.base.scope = new(scopeID)
	p.targetTable, p.reverse = table, reverse
	return p
}

func (p Through[T, M, R]) WhereThrough(predicates ...arel.Predicate[*M]) Through[T, M, R] {
	p.base.scope = new(scopeID)
	p.middle = p.middle.Where(predicates...)
	return p
}
func (p Through[T, M, R]) None() Through[T, M, R] {
	p.base = p.base.None()
	return p
}
func (p Through[T, M, R]) Where(predicates ...arel.Predicate[*R]) Through[T, M, R] {
	p.base = p.base.Where(predicates...)
	return p
}
func (p Through[T, M, R]) Order(orders ...arel.Order[*R]) Through[T, M, R] {
	p.base = p.base.Order(orders...)
	return p
}

// InOrderOf ranks target rows.
func (p Through[T, M, R]) InOrderOf(order arel.ValueOrder[*R]) Through[T, M, R] {
	p.base = p.base.InOrderOf(order)
	return p
}

// InOrderOfThrough ranks rows by a field on the intermediate record.
func (p Through[T, M, R]) InOrderOfThrough(order arel.ValueOrder[*M]) Through[T, M, R] {
	if order != nil && order.ExcludesAll() {
		return p.None()
	}
	filters, orders := sqlcore.ValueOrderClauses(order)
	return p.WhereThrough(filters...).OrderThrough(orders...)
}

// OrderThrough adds a sort key from the middle table in call order.
func (p Through[T, M, R]) OrderThrough(orders ...arel.Order[*M]) Through[T, M, R] {
	for _, o := range orders {
		p.base = p.base.Order(sqlcore.OrderFrom[*R](p.base.source, o))
	}
	return p
}

func (p Through[T, M, R]) Distinct() Through[T, M, R] {
	p.base.scope = new(scopeID)
	p.base.target.query = p.base.target.query.Distinct()
	return p
}
func (p Through[T, M, R]) Preload(nested ...Preloader[R]) Through[T, M, R] {
	p.base = p.base.Preload(nested...)
	return p
}

func (p Through[T, M, R]) path() (string, *scopeID) { return p.base.path() }
func (p Through[T, M, R]) children() []Preloader[R] { return p.base.children() }
func (p Through[T, M, R]) merge(next Preloader[T], scope *scopeID) Preloader[T] {
	return p.joined().merge(next, scope)
}

func (p Through[T, M, R]) joined() Association[T, R] {
	parent, keys, child, foreign := "", p.remote, p.base.source, p.local
	if p.reverse {
		parent, keys, child, foreign = child, foreign, parent, keys
	}
	join := arel.JoinOn(p.middle, joinKeys[R](parent, keys, child, foreign)...)
	p.base.target.query = p.base.target.query.Join(join)
	return p.base
}

// CountExpr preserves both scopes and counts repeated links unless Distinct is set.
func (p Through[T, M, R]) CountExpr() arel.Expr[*T, int64] {
	a := p.joined()
	if a.childKeys != nil {
		return sqlcore.ReferencedCount[*T](a.target.query, a.source, p.owner, a.columns)
	}
	return sqlcore.AssociationCount[*T](a.target.query, a.source, p.owner, a.columns)
}

// Join exposes the scoped targets under alias. Include owner keys in the
// derived table so DISTINCT keeps targets shared by different owners.
func (p Through[T, M, R]) Join(alias string) arel.Join[*T] {
	q := p.joined().target.query
	terms := []arel.Term[*R]{sqlcore.AllColumns[*R]()}
	var on []arel.Predicate[*T]
	for i, name := range p.owner {
		field := fmt.Sprintf("_grail_owner_%d", i)
		terms = append(terms, arel.Ref[*R](p.base.source, arel.Column[*R, any](p.base.columns[i])).As(field))
		if p.base.childKeys != nil {
			on = append(on, sqlcore.ForeignKeyJoinEqual[*T](alias, field, "", name))
		} else {
			on = append(on, sqlcore.ForeignKeyJoinEqual[*T]("", name, alias, field))
		}
	}
	return sqlcore.JoinOnAs(q.Project(terms...), alias, on...)
}

func (p Through[T, M, R]) For(owner *T) Relation[R] { return p.joined().For(owner) }
func (p Through[T, M, R]) load(ctx context.Context, db DB, owners []*T) error {
	return p.joined().load(ctx, db, owners)
}

// Links adds explicit middle-table writes to an unscoped path with two
// independent foreign keys. Applying a scope returns a read-only Through.
type Links[T, M, R any] struct {
	create    func(context.Context, DB, ...arel.Assignment[*M]) (M, error)
	remove    func(context.Context, DB, []arel.Predicate[*M]) (int64, error)
	targetKey func(*R) []arel.Argument
	Through[T, M, R]
}

func newLinks[T, M, R any](path Through[T, M, R], targetKey func(*R) []arel.Argument, create func(context.Context, DB, ...arel.Assignment[*M]) (M, error), remove func(context.Context, DB, []arel.Predicate[*M]) (int64, error)) Links[T, M, R] {
	return Links[T, M, R]{Through: path, create: create, remove: remove, targetKey: targetKey}
}

func (p Links[T, M, R]) linkKeys(owner T, target R) ([]arel.Argument, []arel.Argument, error) {
	left, right := p.base.key(&owner), p.targetKey(&target)
	if len(left) == 0 || len(left) != len(p.base.columns) || len(right) == 0 || len(right) != len(p.local) {
		return nil, nil, fmt.Errorf("%s: complete owner and target keys required", p.base.name)
	}
	return left, right, nil
}

// CreateLink inserts a middle record for existing endpoints. The store
// enforces writable fields, timestamps and duplicate assignment checks.
func (p Links[T, M, R]) CreateLink(ctx context.Context, db DB, owner T, target R, fields ...arel.Assignment[*M]) (M, error) {
	left, right, err := p.linkKeys(owner, target)
	if err != nil {
		var zero M
		return zero, err
	}
	fields = slices.Clip(fields)
	add := func(cols []string, key []arel.Argument) {
		for i, v := range key {
			fields = append(fields, sqlcore.ColumnSetKey[*M](cols[i], v))
		}
	}
	add(p.base.columns, left)
	add(p.local, right)
	return p.create(ctx, db, fields...)
}

// DeleteLinks removes at most one matching link, using a native cardinality guard.
func (p Links[T, M, R]) DeleteLinks(ctx context.Context, db DB, owner T, target R) (int64, error) {
	left, right, err := p.linkKeys(owner, target)
	if err != nil {
		return 0, err
	}
	var filters []arel.Predicate[*M]
	match := func(table string, keys, cols []string, args []arel.Argument) {
		if table != "" {
			filters = append(filters, sqlcore.References[*M](table, keys, cols, args))
			return
		}
		for i, v := range args {
			filters = append(filters, sqlcore.ColumnEqualKey[*M](cols[i], v))
		}
	}
	match(p.base.parent, p.owner, p.base.columns, left)
	match(p.targetTable, p.remote, p.local, right)
	return p.remove(ctx, db, filters)
}

func (p Through[T, M, R]) Excluding(rows ...R) Through[T, M, R] {
	p.base = p.base.Excluding(rows...)
	return p
}
func (p Through[T, M, R]) ExcludingQuery(src arel.Scope[*R]) Through[T, M, R] {
	p.base = p.base.ExcludingQuery(src)
	return p
}
