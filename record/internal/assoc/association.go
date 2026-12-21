// Package assoc assembles typed association graphs independently of row decoding.
package assoc

import (
	"context"
	"fmt"
	"slices"

	"github.com/mbriggs/grail/arel"

	"github.com/mbriggs/grail/record/internal/batch"
	"github.com/mbriggs/grail/record/internal/identity"
)

// Preloader ties each association to the row type it can populate.
type Preloader[T, D any] interface {
	load(context.Context, D, []*T) error
	path() (string, *scopeID)
	merge(Preloader[T, D], *scopeID) Preloader[T, D]
}

// Compare scope identity, never SQL text or function pointers. Preload
// preserves the identity. Changing any part of the edge creates a new one.
// A nonzero size ensures distinct allocations have distinct addresses.
type scopeID struct{ _ byte }

// A different scope on the same field is a barrier. Only merge into the
// latest use of each field, retaining the caller's overwrite order.
func branches[T, D any](paths []Preloader[T, D]) []Preloader[T, D] {
	if len(paths) < 2 {
		return paths
	}
	last := make(map[string]int)
	var out []Preloader[T, D]
	for i, next := range paths {
		current := out
		if current == nil {
			current = paths[:i]
		}
		name, scope := next.path()
		if j, ok := last[name]; ok {
			if merged := current[j].merge(next, scope); merged != nil {
				if out == nil {
					out = slices.Clone(paths)[:i]
				}
				out[j] = merged
				continue
			}
		}
		last[name] = len(current)
		if out != nil {
			out = append(out, next)
		}
	}
	if out == nil {
		return paths
	}
	return out
}

// Preload fills associations on existing records in place, in argument order.
func Preload[T, D any](ctx context.Context, db D, rows []T, associations ...Preloader[T, D]) error {
	if len(associations) == 0 || len(rows) == 0 {
		return nil
	}
	owners := pointers(rows)
	for _, a := range branches(associations) {
		if err := a.load(ctx, db, owners); err != nil {
			return err
		}
	}
	return nil
}

func pointers[T any](rows []T) []*T {
	refs := make([]*T, len(rows))
	for i := range rows {
		refs[i] = &rows[i]
	}
	return refs
}

// Loading travels with an immutable relation. Inverse is set by For.
type Loading[T, D any] struct {
	Snapshot func(*T)
	inverse  func(context.Context, D, []*T, []Preloader[T, D]) error
	loaders  []Preloader[T, D]
}

func (l Loading[T, D]) With(loaders ...Preloader[T, D]) Loading[T, D] {
	l.loaders = append(slices.Clip(l.loaders), loaders...)
	return l
}

func (l Loading[T, D]) Populate(ctx context.Context, db D, rows []T) error {
	if l.Snapshot != nil {
		for i := range rows {
			l.Snapshot(&rows[i])
		}
	}
	if l.inverse != nil {
		return l.inverse(ctx, db, pointers(rows), l.loaders)
	}
	return Preload(ctx, db, rows, l.loaders...)
}

// Target keeps driver handles, scanning and relation construction at the adapter.
type Target[R, D, Q any] struct {
	Schema  *batch.Schema[R]
	Build   func(arel.Select[*R], Loading[R, D]) Q
	Batch   func(context.Context, D, arel.Select[*R], string, []string, [][]arel.Argument, func(int, R)) error
	Loading Loading[R, D]
	Query   arel.Select[*R]
	Dialect arel.Dialect
}

// Association describes one directed foreign-key edge. Generated accessors
// read complete keys and assign either a pointer or a collection.
type Association[T, R, D, Q any] struct {
	assign     func(*T, []R)
	scope      *scopeID
	attach     func(*R, *T)
	key        func(*T) []arel.Argument
	source     string
	name       string
	parent     string
	inverse    string
	columns    []string
	childKeys  []string
	parentKeys []string
	target     Target[R, D, Q]
	scoped     bool
}

func NewAssociation[T, R, D, Q any](name string, target Target[R, D, Q], columns []string, key func(*T) []arel.Argument, assign func(*T, []R)) Association[T, R, D, Q] {
	return Association[T, R, D, Q]{name: name, scope: new(scopeID), target: target, columns: slices.Clone(columns), key: key, assign: assign}
}

func (a Association[T, R, D, Q]) path() (string, *scopeID)    { return a.name, a.scope }
func (a Association[T, R, D, Q]) children() []Preloader[R, D] { return a.target.Loading.loaders }
func (a Association[T, R, D, Q]) merge(next Preloader[T, D], scope *scopeID) Preloader[T, D] {
	branch, ok := next.(interface{ children() []Preloader[R, D] })
	if !ok || scope == nil || scope != a.scope {
		return nil
	}
	return a.Preload(branch.children()...)
}

// WithInverse identifies the singular back-reference of a direct foreign key.
// Generated associations pair the two sides after resolving field names.
func (a Association[T, R, D, Q]) WithInverse(name string, attach func(*R, *T)) Association[T, R, D, Q] {
	a.scope = new(scopeID)
	a.inverse = name
	a.attach = attach
	return a
}

// None clears this edge when preloading, without reusing an inverse or querying.
func (a Association[T, R, D, Q]) None() Association[T, R, D, Q] {
	a.scope = new(scopeID)
	a.scoped = true
	a.target.Query = a.target.Query.None()
	return a
}

func (a Association[T, R, D, Q]) Where(p ...arel.Predicate[*R]) Association[T, R, D, Q] {
	a.scope = new(scopeID)
	a.scoped = true
	a.target.Query = a.target.Query.Where(p...)
	return a
}

// InOrderOf keeps inverse reuse available for unfiltered preferences.
func (a Association[T, R, D, Q]) InOrderOf(order arel.ValueOrder[*R]) Association[T, R, D, Q] {
	if order != nil && order.ExcludesAll() {
		return a.None()
	}
	filters, orders := arel.ValueOrderClauses(order)
	if len(filters) > 0 {
		a = a.Where(filters...)
	}
	return a.Order(orders...)
}

func (a Association[T, R, D, Q]) Order(o ...arel.Order[*R]) Association[T, R, D, Q] {
	a.scope = new(scopeID)
	a.target.Query = a.target.Query.Order(o...)
	return a
}
func (a Association[T, R, D, Q]) Preload(nested ...Preloader[R, D]) Association[T, R, D, Q] {
	a.target.Loading = a.target.Loading.With(nested...)
	return a
}

// WithParentKeys records the referenced columns of a reverse association.
func (a Association[T, R, D, Q]) WithParentKeys(keys []string) Association[T, R, D, Q] {
	a.scope = new(scopeID)
	a.parentKeys = slices.Clone(keys)
	return a
}

// WithForeignKeys records the owner's referencing columns on a belongs-to edge.
func (a Association[T, R, D, Q]) WithForeignKeys(keys []string) Association[T, R, D, Q] {
	a.scope = new(scopeID)
	a.childKeys = slices.Clone(keys)
	return a
}

// Join keeps target filters inside the joined relation, including for Left joins.
func (a Association[T, R, D, Q]) Join(alias string) arel.Join[*T] {
	if a.childKeys != nil {
		return arel.JoinOnAs(a.target.Query, alias, joinKeys[T](alias, a.columns, "", a.childKeys)...)
	}
	return arel.JoinOnAs(a.target.Query, alias, joinKeys[T]("", a.parentKeys, alias, a.columns)...)
}

// Keep the referenced columns on the left for SQLite collation and affinity.
func joinKeys[T any](parent string, keys []string, child string, foreign []string) []arel.Predicate[*T] {
	if (parent == "" && child == "") || len(keys) == 0 || len(keys) != len(foreign) {
		return []arel.Predicate[*T]{arel.InvalidPredicate[*T](fmt.Errorf("record: association join requires an alias and complete keys"))}
	}
	on := make([]arel.Predicate[*T], len(keys))
	for i, key := range keys {
		on[i] = arel.ForeignKeyJoinEqual[*T](parent, key, child, foreign[i])
	}
	return on
}

// CountExpr correlates the scoped children to the current owner row.
func (a Association[T, R, D, Q]) CountExpr() arel.Expr[*T, int64] {
	return arel.AssociationCount[*T](a.target.Query, a.source, a.parentKeys, a.columns)
}

// WithParent resolves reverse keys through the referenced table.
func (a Association[T, R, D, Q]) WithParent(table string, keys []string) Association[T, R, D, Q] {
	if len(keys) != len(a.columns) || table == "" {
		//grail:panic preserve the constructor contract for invalid API usage
		panic("invalid parent key")
	}
	a.scope = new(scopeID)
	a.parent, a.parentKeys = table, slices.Clone(keys)
	return a
}

func (a Association[T, R, D, Q]) resolved() Association[T, R, D, Q] {
	if a.parent != "" {
		a.target.Query, a.source = a.target.Query.JoinParent(a.parent, a.source, a.parentKeys, a.columns)
		a.columns = a.parentKeys
	}
	return a
}

// For builds a normal relation scoped to one owner's key.
// It preserves the caller's owner address when attaching inverses.
func (a Association[T, R, D, Q]) For(owner *T) Q {
	key := a.key(owner)
	// A direct scope stays a filter for UPDATE and DELETE. Through scopes
	// and batched loads still need the joined source for key matching.
	if a.source != "" {
		a = a.resolved()
	}
	q := a.target
	if a.parent != "" && a.source == "" && len(key) == len(a.columns) && len(key) > 0 {
		q.Query = q.Query.Where(arel.References[*R](a.parent, a.parentKeys, a.columns, key))
	} else {
		var foreign []string
		if a.source == "" {
			foreign = a.columns
		}
		q.Query = q.Query.WhereAssociationKey(a.source, a.columns, key, foreign)
	}
	if a.attach != nil {
		q.Loading.inverse = func(ctx context.Context, db D, children []*R, nested []Preloader[R, D]) error {
			// A direct query can return only part of the collection.
			// Reuse the owner, but never treat these rows as its full edge.
			back := loaded[T]{name: a.inverse, rows: []*T{owner}}
			if err := loadNested(ctx, db, &loaded[R]{rows: children}, &back, nested); err != nil {
				return fmt.Errorf("%s: %w", a.name, err)
			}
			if !back.replaced {
				for _, child := range children {
					a.attach(child, owner)
				}
			}
			return nil
		}
	}
	return q.Build(q.Query, q.Loading)
}

// Slot zero represents an incomplete reference. Reuse identical input
// tuples only. The database still decides equality against the target table.
func (a Association[T, R, D, Q]) ownerKeys(owners []*T) ([][]arel.Argument, []int) {
	if a.target.Query.IsNone() {
		return nil, nil
	}
	return UniqueKeys(owners, a.key)
}

// UniqueKeys retains the first occurrence and returns one-based positions.
// An incomplete key maps to slot zero.
func UniqueKeys[T any](owners []T, read func(T) []arel.Argument) ([][]arel.Argument, []int) {
	var keys [][]arel.Argument
	slots := make([]int, len(owners))
	buckets := make(map[uint64]int, len(owners))
	var previous []int
	for i, owner := range owners {
		key := read(owner)
		if len(key) == 0 {
			continue
		}
		hash := arel.HashArguments(key)
		for slot := buckets[hash]; slot != 0; slot = previous[slot-1] {
			if slices.EqualFunc(keys[slot-1], key, arel.Argument.Equal) {
				slots[i] = slot
				break
			}
		}
		if slots[i] != 0 {
			continue
		}
		previous = append(previous, buckets[hash])
		buckets[hash] = len(keys) + 1
		keys = append(keys, key)
		slots[i] = len(keys)
	}
	return keys, slots
}

func (a Association[T, R, D, Q]) load(ctx context.Context, db D, owners []*T) error {
	if len(a.columns) == 0 {
		return fmt.Errorf("%s: no target columns", a.name)
	}
	a = a.resolved()
	keys, slots := a.ownerKeys(owners)
	if len(keys) == 0 {
		// Check the entire edge, including through filters, before replacing
		// previously loaded data. No key transfer or database call is needed.
		if _, _, err := a.target.Query.BuildFor(a.target.Dialect); err != nil {
			return fmt.Errorf("%s: %w", a.name, err)
		}
		for _, owner := range owners {
			a.assign(owner, nil)
		}
		return nil
	}
	matches, err := a.matches(ctx, db, keys)
	if err != nil {
		return fmt.Errorf("%s: %w", a.name, err)
	}
	children, parents, visited := a.nestedRows(owners, slots, matches)
	back := loaded[T]{rows: parents}
	if a.attach != nil {
		back.name = a.inverse
	}
	if err := loadNested(ctx, db, &loaded[R]{name: a.name, rows: children, forward: a.scope}, &back, a.target.Loading.loaders); err != nil {
		return fmt.Errorf("%s: %w", a.name, err)
	}
	for i, owner := range owners {
		slot := slots[i]
		// Consume each populated slot once, at its first owner.
		if a.attach != nil && !back.replaced && visited[slot] {
			visited[slot] = false
			for j := range matches[slot] {
				a.attach(&matches[slot][j], owner)
			}
		}
		a.assign(owner, matches[slot])
	}
	return nil
}

func (a Association[T, R, D, Q]) matches(ctx context.Context, db D, keys [][]arel.Argument) ([][]R, error) {
	matches := make([][]R, len(keys)+1)
	size, err := KeyBatchSize(a.target.Query, a.target.Dialect, len(a.columns))
	if err != nil {
		return nil, err
	}
	offset := 1
	for batch := range slices.Chunk(keys, size) {
		err := a.target.Batch(ctx, db, a.target.Query, a.source, a.columns, batch, func(index int, row R) {
			slot := offset + index
			matches[slot] = append(matches[slot], row)
		})
		if err != nil {
			return nil, err
		}
		offset += len(batch)
	}
	return matches, nil
}

// Back references have a different target relation type. Only an unfiltered
// direct edge can reuse the already loaded owner.
func (a Association[T, R, D, Q]) backref(back *loaded[R]) ([]Preloader[R, D], bool, error) {
	if a.name != back.name {
		return nil, false, nil
	}
	// After two hops we are back at the field still being assembled.
	// A second load here would be overwritten by the pending assignment.
	if back.forward != nil {
		if a.scope != back.forward && (a.scoped || a.target.Query.Ordered()) {
			return nil, false, fmt.Errorf("%s: specify filters and order on the first occurrence or reuse the same association", a.name)
		}
		return a.target.Loading.loaders, true, nil
	}
	back.replaced = a.scoped
	if a.scoped {
		return nil, false, nil
	}
	// Reuse skips execution, but an explicit order must still compile.
	if a.target.Query.Ordered() {
		if _, _, err := a.target.Query.BuildFor(a.target.Dialect); err != nil {
			return nil, false, fmt.Errorf("%s: %w", a.name, err)
		}
	}
	return a.target.Loading.loaders, true, nil
}

// A name identifies the association that can reach these exact rows.
// Walking an inverse swaps the two sides and consumes one preload level.
// Re-querying the forward edge would populate copies discarded on assignment.
type loaded[T any] struct {
	forward *scopeID
	name    string
	rows    []*T
	// A scoped load supplies its own inverse. Attach the original owners
	// only if the last request along this path leaves them in effect.
	replaced bool
}

func loadNested[T, R, D any](ctx context.Context, db D, current *loaded[T], back *loaded[R], loaders []Preloader[T, D]) error {
	if len(current.rows) == 0 {
		return nil
	}
	for _, next := range branches(loaders) {
		if edge, ok := next.(interface {
			backref(*loaded[R]) ([]Preloader[R, D], bool, error)
		}); ok && back.name != "" {
			more, reuse, err := edge.backref(back)
			if err != nil {
				return err
			}
			if reuse {
				if err := loadNested(ctx, db, back, current, more); err != nil {
					return err
				}
				continue
			}
		}
		if err := next.load(ctx, db, current.rows); err != nil {
			return err
		}
	}
	return nil
}

func (a Association[T, R, D, Q]) Excluding(rows ...R) Association[T, R, D, Q] {
	if len(rows) == 0 {
		return a
	}
	return a.Where(identity.Rows(a.target.Schema, rows))
}

func (a Association[T, R, D, Q]) ExcludingQuery(src arel.Scope[*R]) Association[T, R, D, Q] {
	return a.Where(identity.Query(a.target.Schema, src))
}

func (a Association[T, R, D, Q]) nestedRows(owners []*T, slots []int, matches [][]R) ([]*R, []*T, []bool) {
	// Build pointers only after all appends. Nested inverses must point into
	// the final slices, including when the parent itself was preloaded.
	var children []*R
	var parents []*T
	visited := make([]bool, len(matches))
	for i, slot := range slots {
		if visited[slot] || len(matches[slot]) == 0 {
			continue
		}
		visited[slot] = true
		if len(a.target.Loading.loaders) > 0 {
			parents = append(parents, owners[i])
		}
		for j := range matches[slot] {
			child := &matches[slot][j]
			if capture := a.target.Loading.Snapshot; capture != nil {
				capture(child)
			}

			if len(a.target.Loading.loaders) > 0 {
				children = append(children, child)
			}
		}
	}
	return children, parents, visited
}
