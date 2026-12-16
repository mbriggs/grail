package job

import (
	"bytes"
	"context"
	"fmt"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
)

var (
	ErrInvalidStep = jobrun.ErrInvalidStep
	ErrResumeLimit = jobrun.ErrResumeLimit
	errYield       = jobrun.ErrYield
)

// ResumePolicy enables sequential steps. Zero MaxResumptions is unlimited.
// A nil Wait uses five seconds. Use Fixed(0,0) to continue immediately.
type ResumePolicy[T any] struct {
	MaxResumptions int
	Wait           Delay
	Queue          Queue[T]
	Priority       *int32
	// External handlers normally resume after an error if they made progress.
	// Transactional handlers always roll back errors, including cursor changes.
	DisableResumeOnError bool
}

type continuationKey = jobrun.StepsKey
type stoppingKey struct{}
type continuation = jobrun.Steps

func loadContinuation(data []byte) (*continuation, error) { return jobrun.LoadSteps(data) }

// Step names a stable position in a job. An isolated step runs in its own attempt.
type Step struct {
	Name     string
	Isolated bool
}

// Run skips a previously completed step. Return each step error immediately.
func (s Step) Run(ctx context.Context, fn func() error) error {
	return s.run(ctx, func(c *continuation, resumed bool) error {
		if len(c.Cursor) != 0 {
			return fmt.Errorf("%w: %q requires a cursor", ErrInvalidStep, s.Name)
		}
		return fn()
	})
}

func (s Step) run(ctx context.Context, fn func(*continuation, bool) error) (err error) {
	c, _ := ctx.Value(continuationKey{}).(*continuation)
	if c == nil || c.Closed {
		return fmt.Errorf("%w: steps require an active handler with Runner.Resume", ErrInvalidStep)
	}
	if c.Stopped != nil {
		return c.Stopped
	}
	defer func() {
		if err != nil {
			c.Stopped = err
		}
	}()
	name := s.Name
	if name == "" || !validText(name) || c.Seen[name] || c.Running {
		return fmt.Errorf("%w: empty, duplicate, nested or invalid name %q", ErrInvalidStep, name)
	}
	i := len(c.Seen)
	if c.ResumePending {
		c.ResumePending = false
		emitStep(c, ctx, ContinuationResumed, ContinuationEvent{Step: c.Current}, 0, nil)
	}
	c.Seen[name] = true
	if i < len(c.Completed) {
		if c.Completed[i] != name {
			return fmt.Errorf("%w: expected %q, got %q", ErrInvalidStep, c.Completed[i], name)
		}
		emitStep(c, ctx, StepSkipped, ContinuationEvent{Step: name}, 0, nil)
		return nil
	}
	resumed := c.Current != ""
	if resumed && c.Current != name {
		return fmt.Errorf("%w: expected %q, got %q", ErrInvalidStep, c.Current, name)
	}
	c.Isolating = c.Isolating || s.Isolated
	if c.Advanced {
		if stopping(ctx) {
			return pauseStep(c, ctx, WorkerStopping)
		}
		if c.Isolating {
			return pauseStep(c, ctx, StepIsolation)
		}
	}
	c.Current = name
	c.Running = true
	defer func() { c.Running = false }()
	if observer(ctx) != nil {
		defer observeStep(c, ctx, name, resumed)(&err)
	}
	if err = fn(c, resumed); err != nil {
		return err
	}
	if c.Stopped != nil {
		return c.Stopped
	}
	c.Completed = append(c.Completed, name)
	c.Current, c.Cursor, c.Advanced = "", nil, true
	return nil
}

func stopping(ctx context.Context) bool {
	done, _ := ctx.Value(stoppingKey{}).(<-chan struct{})
	select {
	case <-ctx.Done():
		return true
	case <-done:
		return true
	default:
		return false
	}
}

// Cursor belongs to one invocation of RunCursor. Only Set updates the checkpoint.
type Cursor[V any] struct {
	ctx     context.Context
	state   *continuation
	value   V
	resumed bool
}

func (c *Cursor[V]) Value() V      { return c.value }
func (c *Cursor[V]) Resumed() bool { return c.resumed }

// Set snapshots the next position and checks for worker shutdown.
func (c *Cursor[V]) Set(value V) error {
	if c.state == nil {
		return ErrInvalidStep
	}
	if c.state.Stopped != nil {
		return c.state.Stopped
	}
	raw, err := marshalPayload(value)
	if err != nil {
		c.state.Stopped = err
		return err
	}
	c.state.Cursor, c.value = raw, value
	return c.Checkpoint()
}

// Checkpoint interrupts the current step if the worker is shutting down.
func (c *Cursor[V]) Checkpoint() error {
	if c.state == nil {
		return ErrInvalidStep
	}
	return Checkpoint(c.ctx)
}

// Checkpoint checks for graceful shutdown inside a running step. A plain
// step restarts at its beginning, so its work must be safe to repeat.
func Checkpoint(ctx context.Context) error {
	c, _ := ctx.Value(continuationKey{}).(*continuation)
	if c == nil || !c.Running || c.Closed {
		return ErrInvalidStep
	}
	if stopping(ctx) {
		return pauseStep(c, ctx, WorkerStopping)
	}
	return c.Stopped
}

// Pause requests another attempt from inside a step. A cursorless step
// starts over, so it should derive remaining work from durable state.
func Pause(ctx context.Context) error {
	c, _ := ctx.Value(continuationKey{}).(*continuation)
	if c == nil || !c.Running || c.Closed {
		return ErrInvalidStep
	}
	return pauseStep(c, ctx, PauseRequested)
}

// Pause saves the next position and ends this attempt, even on a live worker.
func (c *Cursor[V]) Pause(next V) error {
	if err := c.Set(next); err != nil {
		return err
	}
	return pauseStep(c.state, c.ctx, PauseRequested)
}

// RunCursor restores a typed JSON cursor, or uses start for a new step.
// Run steps serially on the handler goroutine.
func RunCursor[V any](ctx context.Context, s Step, start V, fn func(*Cursor[V]) error) error {
	return s.run(ctx, func(state *continuation, resumed bool) error {
		if resumed {
			if len(state.Cursor) == 0 {
				return fmt.Errorf("%w: missing cursor for %q", ErrInvalidStep, s.Name)
			}
			var saved V
			if err := unmarshalPayload(state.Cursor, &saved); err != nil {
				return err
			}
			start = saved
		}
		initial, err := marshalPayload(start)
		if err != nil {
			return err
		}
		state.Cursor = initial
		cursor := &Cursor[V]{ctx: ctx, state: state, value: start, resumed: resumed}
		defer func() {
			cursor.state = nil
			state.Advanced = state.Advanced || !bytes.Equal(initial, state.Cursor)
		}()
		return fn(cursor)
	})
}

// Only a single chain of wrappers around a pause commits a page.
// errors.Is alone would also accept a pause joined with a write failure.
func wrappedOnly(err, target error) bool {
	return errtree.Single(err, func(e error) bool { return e == target })
}

func (p *ResumePolicy[T]) finish(a *attemptResult, c *continuation, tx bool, err error) error {
	execution, _ := Current(a.ctx)
	c.Transactional = tx
	policy := jobrun.Resume{MaxResumptions: p.MaxResumptions, DisableResumeOnError: p.DisableResumeOnError, Wait: p.Wait, Queue: string(p.Queue), Priority: p.Priority}
	d, err := policy.Resolve(c, execution.Resumptions, err)
	if d.Progress != nil {
		a.result = resolution{action: reschedule, progress: d.Progress, cause: d.Cause, wait: d.Wait, priority: d.Priority, queue: d.Queue}
	}
	return err
}
