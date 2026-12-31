// Package txhooks coordinates callbacks across nested record transactions.
package txhooks

import (
	"errors"

	"github.com/mbriggs/grail/internal/assert"
)

var ErrUnmanaged = errors.New("record: cannot observe the outer transaction")
var ErrNil = errors.New("record: nil transaction callback")

type Hooks struct {
	rollbackOnly     error
	parent           *Hooks
	commit, rollback []func()
	closed           bool
}

func (h *Hooks) CommitError() error { return h.rollbackOnly }

func (h *Hooks) Nested() bool { return h.parent != nil }

func (h *Hooks) Child() Hooks { return Hooks{parent: h} }

func (h *Hooks) Commit() {
	assert.That(!h.closed, "record: transaction already resolved")
	if h.parent != nil {
		h.parent.commit = append(h.parent.commit, h.commit...)
		h.parent.rollback = append(h.parent.rollback, h.rollback...)
		h.Close()
		return
	}
	callbacks := h.commit
	h.Close()
	assert.That(h.commit == nil && h.rollback == nil, "record: callback lists survived resolution")
	for _, f := range callbacks {
		f()
	}
}

func (h *Hooks) Rollback() {
	assert.That(!h.closed, "record: transaction already resolved")
	callbacks := h.rollback
	h.Close()
	assert.That(h.commit == nil && h.rollback == nil, "record: callback lists survived resolution")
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

// End leaves the rollback callbacks of a savepoint to its parent, because the whole
// transaction is over without a commit. The outermost one runs them.
func (h *Hooks) End(err error) {
	assert.That(!h.closed && h.parent != nil, "record: only an open savepoint can end with its transaction")
	h.parent.rollback = append(h.parent.rollback, h.rollback...)
	h.Fail(err)
}

func (h *Hooks) Closed() bool { return h.closed }

// Close drops callbacks when the database outcome cannot be confirmed.
func (h *Hooks) Close() { *h = Hooks{closed: true} }
