package job

import (
	"context"

	"github.com/mbriggs/grail/internal/jobrun"
)

// ErrAborted reports a hook that returned nil without invoking next.
// A producer rolls back its enqueue. A runner discards the attempt.
var ErrAborted = jobrun.ErrAborted

// Next runs the operation synchronously with the supplied context.
// Call it at most once, during the hook, on the same goroutine.
type Next func(context.Context) error
