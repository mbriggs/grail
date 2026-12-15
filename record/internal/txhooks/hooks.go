// Package txhooks tracks the callbacks of one transaction or savepoint.
// Drivers decide when an outcome is known. A transaction belongs to one
// goroutine and callbacks run synchronously in registration order.
package txhooks

import "errors"

var ErrUnmanaged = errors.New("record: cannot observe the outer transaction")
var ErrNil = errors.New("record: nil transaction callback")

type Hooks struct {
	parent           *Hooks
	pending          pending
	commit, rollback []func()
	closed           bool
	rollbackOnly     error
}

func (h *Hooks) Nested() bool { return h.parent != nil }

func (h *Hooks) Child() Hooks { return Hooks{parent: h} }

func (h *Hooks) Commit() {
	if h.parent != nil {
		for _, e := range h.pending.order {
			h.parent.pending.set(e.key, e.work)
		}
		h.parent.commit = append(h.parent.commit, h.commit...)
		h.parent.rollback = append(h.parent.rollback, h.rollback...)
		h.Close()
		return
	}
	callbacks := h.commit
	h.Close()
	for _, f := range callbacks {
		f()
	}
}

func (h *Hooks) Rollback() {
	callbacks := h.rollback
	h.Close()
	for _, f := range callbacks {
		f()
	}
}

// Fail drops unconfirmed callbacks and leaves any parent responsible for undo.
// A successful rollback there also recovers any enclosing transaction.
func (h *Hooks) Fail(err error) {
	if h.parent != nil && h.parent.rollbackOnly == nil {
		h.parent.rollbackOnly = err
	}
	h.Close()
}

// Close drops callbacks when the database outcome cannot be confirmed.
func (h *Hooks) Close() { *h = Hooks{closed: true} }
