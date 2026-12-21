package job

import (
	"context"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
)

func emitStep(c *continuation, ctx context.Context, kind EventKind, info Event, duration time.Duration, cause error) {
	o := observer(ctx)
	if o == nil {
		return
	}
	info.CompletedSteps = len(c.Completed)
	if info.CompletedSteps > 0 {
		info.LastCompleted = c.Completed[info.CompletedSteps-1]
	}
	execution, _ := Current(ctx)
	info.Kind, info.Execution, info.Duration, info.Cause, info.InTransaction = kind, execution, duration, cause, c.Transactional
	o.emit(ctx, info)
}

func pauseStep(c *continuation, ctx context.Context, reason string) error {
	if c.Stopped == nil {
		c.Stopped = errYield
		c.Reason = reason
		emitStep(c, ctx, ContinuationInterrupted, Event{Step: c.Current, Reason: reason}, 0, nil)
	}
	return c.Stopped
}

// Finish even when the step panics. The runner still owns panic recovery.
func observeStep(c *continuation, ctx context.Context, name string, resumed bool) func(*error) {
	info := Event{Step: name, Resumed: resumed}
	start := time.Now()
	emitStep(c, ctx, StepStarted, info, 0, nil)
	return func(err *error) {
		cause := *err
		v := recover()
		assert.Rethrow(v)
		if v != nil {
			cause = errors.New("job: step panicked")
		} else if errtree.Only(cause, errYield) {
			info.Reason = c.Reason
			cause = nil
		}
		emitStep(c, ctx, StepFinished, info, time.Since(start), cause)
		if v != nil {
			//grail:panic propagate the original callback panic after reporting it
			panic(v)
		}
	}
}
