package txhooks

import "sync/atomic"

// Scope identifies one transaction's callbacks without exposing the database
// handle. A zero scope is invalid. A pool is an explicit idle scope.
type Scope struct {
	hooks  *Hooks
	closed error
}

func NewScope(h *Hooks, closed error) Scope { return Scope{hooks: h, closed: closed} }

// Idle reports whether starting work here owns the outer commit. An
// unmanaged transaction has no observable commit and is never idle.
func (s Scope) Idle() bool { return s.closed != nil && s.hooks == nil }

func (s Scope) validate() error {
	if s.closed == nil {
		return ErrUnmanaged
	}
	if s.hooks != nil && s.hooks.closed {
		return s.closed
	}
	return nil
}

// AfterCommit registers f or runs it immediately for an idle scope.
func (s Scope) AfterCommit(f func()) error { return s.register(true, f) }

// AfterRollback registers f or does nothing for an idle scope.
func (s Scope) AfterRollback(f func()) error { return s.register(false, f) }

func (s Scope) register(commit bool, f func()) error {
	if err := s.validate(); err != nil {
		return err
	}
	if f == nil {
		return ErrNil
	}
	switch {
	case s.hooks == nil:
		if commit {
			f()
		}
	case commit:
		s.hooks.commit = append(s.hooks.commit, f)
	default:
		s.hooks.rollback = append(s.hooks.rollback, f)
	}
	return nil
}

// AfterAll validates every scope before mutating any callback list. Register
// while all handles are exclusively held. Independent connections can finish
// on different goroutines once registration has returned.
func AfterAll(f func(), scopes ...Scope) error {
	if f == nil {
		return ErrNil
	}
	var count int64
	for _, s := range scopes {
		if err := s.validate(); err != nil {
			return err
		}
		if s.hooks != nil {
			count++
		}
	}
	if count == 0 {
		f()
		return nil
	}
	var remaining atomic.Int64
	remaining.Store(count)
	committed := func() {
		if remaining.Add(-1) == 0 {
			f()
		}
	}
	for _, s := range scopes {
		if s.hooks != nil {
			s.hooks.commit = append(s.hooks.commit, committed)
		}
	}
	return nil
}
