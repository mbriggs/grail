package errtree

import "fmt"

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
