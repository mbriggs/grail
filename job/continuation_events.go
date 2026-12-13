package job

import (
	"context"
	"errors"
	"time"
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
	Resumed        bool
	CompletedSteps int
	LastCompleted  string
	Reason         PauseReason
}

func (c *continuation) emit(ctx context.Context, kind EventKind, info ContinuationEvent, duration time.Duration, cause error) {
	o := observer(ctx)
	if o == nil {
		return
	}
	info.CompletedSteps = len(c.Completed)
	if info.CompletedSteps > 0 {
		info.LastCompleted = c.Completed[info.CompletedSteps-1]
	}
	execution, _ := Current(ctx)
	o.emit(ctx, Event{Kind: kind, Execution: execution, Continuation: &info, Duration: duration, Cause: cause, InTransaction: c.transactional})
}

func (c *continuation) pause(ctx context.Context, reason PauseReason) error {
	if c.stopped == nil {
		c.stopped = errYield
		c.reason = reason
		c.emit(ctx, ContinuationInterrupted, ContinuationEvent{Step: c.Current, Reason: reason}, 0, nil)
	}
	return c.stopped
}

// Finish even when the step panics. The runner still owns panic recovery.
func (c *continuation) observeStep(ctx context.Context, name string, resumed bool) func(*error) {
	info := ContinuationEvent{Step: name, Resumed: resumed}
	start := time.Now()
	c.emit(ctx, StepStarted, info, 0, nil)
	return func(err *error) {
		cause := *err
		v := recover()
		if v != nil {
			cause = errors.New("job: step panicked")
		} else if wrappedOnly(cause, errYield) {
			info.Reason = c.reason
			cause = nil
		}
		c.emit(ctx, StepFinished, info, time.Since(start), cause)
		if v != nil {
			panic(v)
		}
	}
}
