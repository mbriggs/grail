package errtree

import (
	"context"
	"fmt"
)

// RollbackError preserves the operation for diagnostics while allowing
// errors.Is and errors.As to match only the failed rollback.
type RollbackError struct {
	OpErr       error
	RollbackErr error
}

func (e *RollbackError) Error() string {
	return fmt.Sprintf("rollback failed: %v (operation: %v)", e.RollbackErr, e.OpErr)
}

func (e *RollbackError) Unwrap() error { return e.RollbackErr }

// endedError is a canceled savepoint whose whole transaction is over without a commit.
// Being a type of its own, it is never taken for the operation's error returned directly,
// which is how a caller knows that only the savepoint was undone.
type endedError struct{ operation error }

func (e *endedError) Error() string { return e.operation.Error() + " (the transaction ended with it)" }
func (e *endedError) Unwrap() error { return e.operation }

// Ended reports a savepoint that had nothing left to roll back. A cancellation stays
// recognizable. Any other operation error is hidden like after a failed rollback, because a
// caller that handles it, such as a missing row, would go on using the dead transaction.
func Ended(operation, rollback error) error {
	//nolint:errorlint // An inner savepoint has said it already.
	if _, said := operation.(*endedError); said {
		return operation
	}
	if Only(operation, context.Canceled) || Only(operation, context.DeadlineExceeded) {
		return &endedError{operation}
	}
	return &RollbackError{OpErr: operation, RollbackErr: rollback}
}
