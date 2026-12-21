package job

import (
	"context"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
)

// PauseReason describes a cooperative interruption, before acknowledgement.
type PauseReason string

const (
	PauseRequested PauseReason = "pause"
	WorkerStopping PauseReason = "stopping"
	StepIsolation  PauseReason = "isolating"
)

// ContinuationEvent is an independent snapshot. Step is empty at boundaries
// between steps. Cursors may contain application data and are never included.
type ContinuationEvent struct {
	Step           string
	LastCompleted  string
	Reason         PauseReason
	CompletedSteps int
	Resumed        bool
}

func emitStep(c *continuation, ctx context.Context, kind EventKind, info ContinuationEvent, duration time.Duration, cause error) {
	o := observer(ctx)
	if o == nil {
		return
	}
	info.CompletedSteps = len(c.Completed)
	if info.CompletedSteps > 0 {
		info.LastCompleted = c.Completed[info.CompletedSteps-1]
	}
	execution, _ := Current(ctx)
	o.emit(ctx, Event{Kind: kind, Execution: execution, Continuation: &info, Duration: duration, Cause: cause, InTransaction: c.Transactional})
}

func pauseStep(c *continuation, ctx context.Context, reason PauseReason) error {
	if c.Stopped == nil {
		c.Stopped = errYield
		c.Reason = string(reason)
		emitStep(c, ctx, ContinuationInterrupted, ContinuationEvent{Step: c.Current, Reason: reason}, 0, nil)
	}
	return c.Stopped
}

// Finish even when the step panics. The runner still owns panic recovery.
func observeStep(c *continuation, ctx context.Context, name string, resumed bool) func(*error) {
	info := ContinuationEvent{Step: name, Resumed: resumed}
	start := time.Now()
	emitStep(c, ctx, StepStarted, info, 0, nil)
	return func(err *error) {
		cause := *err
		v := recover()
		assert.Rethrow(v)
		if v != nil {
			cause = errors.New("job: step panicked")
		} else if errtree.Only(cause, errYield) {
			info.Reason = PauseReason(c.Reason)
			cause = nil
		}
		emitStep(c, ctx, StepFinished, info, time.Since(start), cause)
		if v != nil {
			//grail:panic propagate the original callback panic after reporting it
			panic(v)
		}
	}
}
