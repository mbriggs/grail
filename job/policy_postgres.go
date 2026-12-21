//go:build !grail_sqlite

package job

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime/debug"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
)

// Rule matches one class of errors. A retry rule needs a stable Name.
// Multiple causes matching the same rule share a persisted attempt budget.
// A discard rule needs only Match and Discard.
type Rule[T any] struct {
	Match    func(error) bool
	Wait     Delay  // nil selects three seconds
	Priority *int32 // nil keeps current priority
	// Handle runs on discard or exhaustion before Runner.OnStop. Success
	// consumes the job. The value is nil if argument decoding failed.
	Handle   func(context.Context, pgx.Tx, *T, Stop) error
	Name     string
	Queue    Queue[T] // optional destination for the next attempt
	Attempts int      // includes the first failure, zero selects five
	Discard  bool
	Report   bool // Report handled retries and explicit discards before dispatch.
}

// Runner applies the first matching rule. Keep rules immutable while polling.
// OnStop may perform short database work on discard or terminal failure.
// It runs after handler rollback, in the acknowledgement transaction.
type Runner[T any] struct {
	Resume *ResumePolicy[T]
	// Resolve runs after decoding on every attempt, before AroundPerform.
	// The transaction is nil for external jobs.
	Resolve           func(context.Context, pgx.Tx, *T) error
	AroundPerform     Hook[T]
	OnStop            func(context.Context, pgx.Tx, Stop) error
	Queue             Queue[T]
	Rules             []Rule[T]
	DispatchBatchSize int // zero selects DefaultBatchSize
}

func (r Runner[T]) validate() error {
	if err := validateQueueName(string(r.Queue)); err != nil {
		return err
	}
	if r.DispatchBatchSize < 0 || r.DispatchBatchSize > math.MaxInt32 {
		return errors.New("job: invalid dispatch batch size")
	}
	if p := r.Resume; p != nil && (p.MaxResumptions < 0 || !jobrun.ValidOverride(string(p.Queue))) {
		return errors.New("job: invalid resume policy")
	}
	return jobrun.ValidateRules(r.Rules, Rule[T].policy)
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
	priority      *int32
	handle        func(context.Context, pgx.Tx, Stop) error
	cause         error
	rule          string
	queue         string
	progress      []byte
	wait          time.Duration
	action        outcome
	reportHandled bool
}

// Named failures consume only their own budget. Claims that crashed before
// finalizing consume the default budget, even for unlimited retry rules.
func (c claim) defaultAttempt() int {
	return jobrun.DefaultAttempt(c.attempt, c.counts)
}

func (r Runner[T]) resolve(c claim, value *T, err error) (result resolution) {
	if err == nil {
		return resolution{}
	}
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			result = resolution{action: park, cause: errors.Join(err, fmt.Errorf("job policy panic: %v\n%s", v, debug.Stack()))}
		}
	}()
	result = resolution{action: park, cause: err}
	if hookSkipped(err) {
		return resolution{action: discard, cause: ErrAborted}
	}
	if errors.Is(err, errClaimExpired) {
		return result
	}
	if d, ok := jobrun.Decide(r.Rules, Rule[T].policy, c.counts, err); ok {
		result.cause, result.rule, result.reportHandled = d.Cause, d.Name, d.Report
		if d.Retry {
			result.action = reschedule
			result.wait, result.queue, result.priority = d.Wait, d.Queue, d.Priority
		} else if d.Discard {
			result.action = discard
			if d.Index >= 0 {
				handle := r.Rules[d.Index].Handle
				result.handle = func(ctx context.Context, tx pgx.Tx, stop Stop) error { return handle(ctx, tx, value, stop) }
			}
		}
		return result
	}
	if errors.Is(err, ErrInvalidStep) || errors.Is(err, ErrResumeLimit) {
		return result
	}
	if n := c.defaultAttempt(); n < maxAttempts && !errors.Is(err, ErrInvalidPayload) {
		result.action = reschedule
		result.wait = time.Second << max(0, n-1)
	}
	return result
}
