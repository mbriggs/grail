package job

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime/debug"
	"slices"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

// Rule matches one class of errors. A retry rule needs a stable Name.
// Multiple causes matching the same rule share a persisted attempt budget.
// A discard rule needs only Match and Discard.
type Rule[T any] struct {
	Match    func(error) bool
	Wait     Delay  // nil selects three seconds
	Priority *int32 // nil keeps current priority
	// Handle runs on discard or exhaustion before Runner.OnStop. Success
	// consumes the job. It gets the same value as OnStop. A job that is too late, or
	// whose worker died in its last attempt, asks no rule, so use OnStop to hear of those.
	Handle   func(context.Context, record.Tx, *T, Stop) error
	Name     string
	Queue    Queue[T] // optional destination for the next attempt
	Attempts int      // includes the first failure, zero selects five
	Discard  bool
	Report   bool // Report handled retries and explicit discards before dispatch.
}

// Runner applies the first matching rule. Keep rules immutable while polling.
// OnStop may perform short database work on discard or terminal failure.
// It runs after handler rollback, in the acknowledgement transaction. The value is
// the job's own, nil only if it can't be decoded. Resolve hasn't run on it if the job
// never started, as when it is too late, and may have half done its work if it failed. If the transaction is lost, OnStop runs again
// with the same value, so don't change it. A job that isn't
// discarded stays among the failures unless OnStop calls Stop.Settle.
type Runner[T any] struct {
	Resume *ResumePolicy[T]
	// Resolve runs after decoding on every attempt, before AroundPerform.
	// The transaction is nil for external jobs.
	Resolve       func(context.Context, record.Tx, *T) error
	AroundPerform Hook[T]
	OnStop        func(context.Context, record.Tx, *T, Stop) error
	Queue         Queue[T]
	Rules         []Rule[T]
	// Attempts and Wait apply to errors no rule matches. Zero Attempts selects
	// five, including the first. Zero Wait selects the engine's default: doubling
	// from one second up to an hour on PostgreSQL, a fixed three seconds on SQLite.
	Attempts          int
	Wait              time.Duration
	DispatchBatchSize int // PostgreSQL only. Zero selects DefaultBatchSize.
}

func (r Runner[T]) hasCallbacks() bool {
	return r.OnStop != nil || slices.ContainsFunc(r.Rules, func(rule Rule[T]) bool { return rule.Handle != nil })
}

// unstarted decodes the value of a job that may not start, for its callbacks. Call it
// while the claim is still renewed, since an application's decoder can be slow.
func (r Runner[T]) unstarted(payload []byte) *T {
	if !r.hasCallbacks() {
		return nil
	}
	var value T
	if unmarshalPayload(payload, &value) != nil {
		return nil
	}
	return &value
}

func (r Runner[T]) attempts() int {
	if r.Attempts == 0 {
		return jobrun.DefaultAttempts
	}
	return r.Attempts
}

// Bound the shift as well as the delay, since Attempts has no upper limit.
func (r Runner[T]) backoff(n int) time.Duration {
	if r.Wait != 0 {
		return r.Wait
	}
	return min(time.Hour, time.Second<<min(max(0, n-1), 12))
}

func (r Runner[T]) validate() error {
	if err := validateQueueName(string(r.Queue)); err != nil {
		return err
	}
	if r.Attempts < 0 || r.Wait < 0 {
		return fmt.Errorf("job: invalid retry settings for %q", r.Queue)
	}
	if r.DispatchBatchSize < 0 || r.DispatchBatchSize > math.MaxInt32 {
		return errors.New("job: invalid dispatch batch size")
	}
	if p := r.Resume; p != nil && (p.MaxResumptions < 0 || !jobrun.ValidOverride(string(p.Queue))) {
		return errors.New("job: invalid resume policy")
	}
	if err := jobrun.ValidateRules(r.Rules, Rule[T].policy); err != nil {
		return fmt.Errorf("job: queue %q: %w", r.Queue, err)
	}
	return nil
}

func (r Rule[T]) policy() jobrun.Rule {
	return jobrun.Rule{Name: r.Name, Queue: string(r.Queue), Match: r.Match, Discard: r.Discard, Report: r.Report,
		HasHandler: r.Handle != nil, Attempts: r.Attempts, Wait: r.Wait, Priority: r.Priority}
}

type outcome uint8

const (
	acknowledge outcome = iota
	reschedule
	park
	discard
	interrupted
)

type resolution struct {
	onStop        func(context.Context, record.Tx, Stop) error
	priority      *int32
	handle        func(context.Context, record.Tx, Stop) error
	cause         error
	rule          string
	queue         string
	progress      []byte
	kept          []byte // Progress to store with a job that fails or waits.
	wait          time.Duration
	action        outcome
	reportHandled bool
	deferred      bool // Rescheduled without counting this attempt.
}

// Named failures consume only their own budget. Claims that crashed before
// finalizing consume the default budget, even for unlimited retry rules.
func (c claim) defaultAttempt() int {
	return jobrun.DefaultAttempt(c.attempt, c.counts)
}

// resolveWithoutRules decides what an application's rules have no say in.
func (c claim) resolveWithoutRules(err error) (resolution, bool) {
	if hookSkipped(err) {
		return resolution{action: discard, cause: ErrAborted}, true
	}
	if errtree.Exact(err, jobrun.ErrStartedLate) && !c.batched { // A batch would count a deleted job as completed.
		return resolution{action: discard, cause: err}, true
	}
	if errtree.Exact(err, jobrun.ErrStartedLate) || errors.Is(err, errClaimExpired) || errors.Is(err, ErrOutcomeUnknown) {
		return resolution{action: park, cause: err}, true
	}
	if wait, ok := jobrun.Deferral(err); ok {
		return resolution{action: reschedule, cause: err, wait: wait, deferred: true}, true
	}
	return resolution{}, false
}

func (r Runner[T]) resolve(c claim, value *T, err error) (result resolution) {
	if err == nil {
		return resolution{}
	}
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			result = resolution{action: park, cause: errors.Join(err, fmt.Errorf("job policy panic: %w", &report.Panic{Value: v, Stack: debug.Stack()}))}
		}
	}()
	if settled, ok := c.resolveWithoutRules(err); ok {
		return settled
	}
	result = resolution{action: park, cause: err}
	if d, ok := jobrun.Decide(r.Rules, Rule[T].policy, c.counts, err); ok {
		result.cause, result.rule, result.reportHandled = d.Cause, d.Name, d.Report
		if d.Retry {
			result.action = reschedule
			result.wait, result.queue, result.priority = d.Wait, d.Queue, d.Priority
		} else if d.Discard {
			result.action = discard
			if d.Index >= 0 {
				handle := r.Rules[d.Index].Handle
				result.handle = func(ctx context.Context, tx record.Tx, stop Stop) error { return handle(ctx, tx, value, stop) }
			}
		}
		return result
	}
	if errors.Is(err, ErrInvalidStep) || errors.Is(err, ErrResumeLimit) {
		return result
	}
	if n := c.defaultAttempt(); n < r.attempts() && !errors.Is(err, ErrInvalidPayload) {
		result.action = reschedule
		result.wait = r.backoff(n)
	}
	return result
}
