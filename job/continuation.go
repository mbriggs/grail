package job

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrInvalidStep = errors.New("job: invalid continuation step")
	ErrResumeLimit = errors.New("job: resumption limit reached")
	errYield       = errors.New("job: resume requested")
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

type continuationKey struct{}
type stoppingKey struct{}

type progress struct {
	Completed []string        `json:"completed,omitempty"`
	Current   string          `json:"current,omitempty"`
	Cursor    json.RawMessage `json:"cursor,omitempty"`
}

type continuation struct {
	progress
	transactional                        bool
	reason                               PauseReason
	seen                                 map[string]bool
	running, advanced, isolating, closed bool
	stopped                              error
}

func loadContinuation(data []byte) (*continuation, error) {
	if data == nil {
		return nil, fmt.Errorf("%w: install job migration 18 before enabling resumptions", ErrInvalidStep)
	}
	c := &continuation{seen: make(map[string]bool)}
	if err := unmarshalPayload(data, &c.progress); err != nil {
		return nil, err
	}
	if c.Current == "" && len(c.Cursor) != 0 {
		return nil, fmt.Errorf("%w: cursor without step", ErrInvalidPayload)
	}
	return c, nil
}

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
	if c == nil || c.closed {
		return fmt.Errorf("%w: steps require an active handler with Runner.Resume", ErrInvalidStep)
	}
	if c.stopped != nil {
		return c.stopped
	}
	defer func() {
		if err != nil {
			c.stopped = err
		}
	}()
	name := s.Name
	if name == "" || !utf8.ValidString(name) || strings.ContainsRune(name, 0) || c.seen[name] || c.running {
		return fmt.Errorf("%w: empty, duplicate, nested or invalid name %q", ErrInvalidStep, name)
	}
	i := len(c.seen)
	c.seen[name] = true
	if i < len(c.Completed) {
		if c.Completed[i] != name {
			return fmt.Errorf("%w: expected %q, got %q", ErrInvalidStep, c.Completed[i], name)
		}
		c.emit(ctx, StepSkipped, ContinuationEvent{Step: name}, 0, nil)
		return nil
	}
	resumed := c.Current != ""
	if resumed && c.Current != name {
		return fmt.Errorf("%w: expected %q, got %q", ErrInvalidStep, c.Current, name)
	}
	c.isolating = c.isolating || s.Isolated
	if c.advanced {
		if stopping(ctx) {
			return c.pause(ctx, WorkerStopping)
		}
		if c.isolating {
			return c.pause(ctx, StepIsolation)
		}
	}
	c.Current = name
	c.running = true
	defer func() { c.running = false }()
	if observer(ctx) != nil {
		defer c.observeStep(ctx, name, resumed)(&err)
	}
	if err = fn(c, resumed); err != nil {
		return err
	}
	if c.stopped != nil {
		return c.stopped
	}
	c.Completed = append(c.Completed, name)
	c.Current, c.Cursor, c.advanced = "", nil, true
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
	if c.state.stopped != nil {
		return c.state.stopped
	}
	raw, err := marshalPayload(value)
	if err != nil {
		c.state.stopped = err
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
	if c == nil || !c.running || c.closed {
		return ErrInvalidStep
	}
	if stopping(ctx) {
		return c.pause(ctx, WorkerStopping)
	}
	return c.stopped
}

// Pause requests another attempt from inside a step. A cursorless step
// starts over, so it should derive remaining work from durable state.
func Pause(ctx context.Context) error {
	c, _ := ctx.Value(continuationKey{}).(*continuation)
	if c == nil || !c.running || c.closed {
		return ErrInvalidStep
	}
	return c.pause(ctx, PauseRequested)
}

// Pause saves the next position and ends this attempt, even on a live worker.
func (c *Cursor[V]) Pause(next V) error {
	if err := c.Set(next); err != nil {
		return err
	}
	return c.state.pause(c.ctx, PauseRequested)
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
			state.advanced = state.advanced || !bytes.Equal(initial, state.Cursor)
		}()
		return fn(cursor)
	})
}

// Only a single chain of wrappers around a pause commits a page.
// errors.Is alone would also accept a pause joined with a write failure.
func wrappedOnly(err, target error) bool {
	return singleCause(err, func(e error) bool { return e == target })
}

// A singleton Join is a wrapper. At a fork we cannot classify the
// entire error by one branch. Bound malformed or cyclic unwrap chains.
func singleCause(err error, match func(error) bool) bool {
	for depth := 0; depth < 64 && err != nil; depth++ {
		if match(err) {
			return true
		}
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			children := joined.Unwrap()
			if len(children) != 1 {
				return false
			}
			err = children[0]
		} else {
			err = errors.Unwrap(err)
		}
	}
	return false
}

func (p *ResumePolicy[T]) finish(a *attemptResult, c *continuation, tx bool, err error) error {
	if err == nil {
		err = c.stopped
	}
	if err == nil {
		if c.Current != "" || len(c.seen) < len(c.Completed) {
			return fmt.Errorf("%w: missing previously recorded steps", ErrInvalidStep)
		}
		return nil
	}
	yield := wrappedOnly(err, errYield)
	if yield && !wrappedOnly(c.stopped, errYield) {
		return ErrInvalidStep
	}
	if !yield && (tx || p.DisableResumeOnError || !c.advanced) {
		return err
	}
	if !yield && (errors.Is(err, ErrInvalidStep) || errors.Is(err, ErrInvalidPayload) || errors.Is(err, ErrSerialization)) {
		return err
	}
	if yield {
		err = nil
	}
	execution, _ := Current(a.ctx)
	if p.MaxResumptions > 0 && execution.Resumptions >= p.MaxResumptions {
		if err == nil {
			return ErrResumeLimit
		}
		return errors.Join(ErrResumeLimit, err)
	}
	delay := 5 * time.Second
	if p.Wait != nil {
		delay = p.Wait(execution.Resumptions+1, err)
	}
	if delay < 0 {
		return fmt.Errorf("%w: negative resume delay", ErrInvalidStep)
	}
	raw, encodeErr := marshalPayload(c.progress)
	if encodeErr != nil {
		return encodeErr
	}
	a.result = resolution{action: reschedule, progress: raw, cause: err, wait: delay, priority: p.Priority, queue: string(p.Queue)}
	return nil
}
