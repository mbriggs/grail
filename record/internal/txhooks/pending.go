package txhooks

import (
	"context"
	"reflect"
	"slices"

	"github.com/mbriggs/grail/internal/keycmp"
)

// Key identifies one row across savepoints. Values follow the store's key order.
type Key struct {
	Model         reflect.Type
	Schema, Table string
	Values        []any
}

// Pending runs on the live root handle, never on a released savepoint.
type Pending interface {
	Apply(context.Context, any) error
}

type entry struct {
	key  Key
	work Pending
}

type pending struct {
	order []entry
	index map[uint64][]int
}

func (p *pending) find(key Key) (int, uint64) {
	// A bucket is only a hint. Composite and binary keys need exact equality.
	bucket := keycmp.Hash(key.Values)
	for _, i := range p.index[bucket] {
		k := p.order[i].key
		if k.Model == key.Model && k.Schema == key.Schema && k.Table == key.Table && slices.EqualFunc(k.Values, key.Values, keycmp.Equal) {
			return i, bucket
		}
	}
	return -1, bucket
}

func (p *pending) set(key Key, work Pending) {
	i, bucket := p.find(key)
	if i >= 0 {
		p.order[i].work = work
		return
	}
	if p.index == nil {
		p.index = make(map[uint64][]int)
	}
	p.index[bucket] = append(p.index[bucket], len(p.order))
	p.order = append(p.order, entry{key, work})
}

// HasPending is a fast negative check. A child can mask an ancestor's
// pending entry, so a positive result still requires a lookup by key.
func HasPending(scope Scope) bool {
	for h := scope.hooks; h != nil; h = h.parent {
		if len(h.pending.order) != 0 {
			return true
		}
	}
	return false
}

// Lookup reads through parent scopes. A nil entry masks an ancestor's work
// when the child has already applied it or destroyed the row.
func Lookup(scope Scope, key Key) Pending {
	for h := scope.hooks; h != nil; h = h.parent {
		if len(h.pending.order) == 0 {
			continue
		}
		if i, _ := h.pending.find(key); i >= 0 {
			return h.pending.order[i].work
		}
	}
	return nil
}

func Set(scope Scope, key Key, work Pending) error {
	if err := scope.validate(); err != nil {
		return err
	}
	if scope.hooks == nil {
		return ErrUnmanaged
	}
	scope.hooks.pending.set(key, work)
	return nil
}

func (h *Hooks) Flush(ctx context.Context, root any) error {
	if h.rollbackOnly != nil {
		return h.rollbackOnly
	}
	if h.parent != nil {
		return nil
	}
	for _, e := range h.pending.order {
		if e.work == nil {
			continue
		}
		if err := e.work.Apply(ctx, root); err != nil {
			return err
		}
	}
	return nil
}
