package job

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Unlimited allows a matching rule to retry until the handler succeeds.
const Unlimited = -1

// Delay receives the number of failures for this rule, starting at one.
type Delay func(failures int, cause error) time.Duration

// Fixed adds a random fraction of d in [0, jitter) to each delay.
func Fixed(d time.Duration, jitter float64) Delay {
	return func(int, error) time.Duration { return jittered(d, jitter, 0) }
}

// Polynomial follows Active Job's polynomially_longer algorithm. Jitter
// applies to the fourth power term, before the two-second offset.
// Nonpositive failure counts return an invalid (negative) delay.
func Polynomial(jitter float64) Delay {
	return func(n int, _ error) time.Duration {
		if n < 1 {
			return -1
		}
		// 310^4 seconds exceeds time.Duration. Saturate instead of wrapping.
		if n >= 310 {
			return jittered(math.MaxInt64, jitter, 2*time.Second)
		}
		x := int64(n)
		return jittered(time.Duration(x*x*x*x)*time.Second, jitter, 2*time.Second)
	}
}

func jittered(base time.Duration, jitter float64, offset time.Duration) time.Duration {
	if base < 0 || jitter < 0 || math.IsNaN(jitter) || math.IsInf(jitter, 0) {
		return -1
	}
	if base >= math.MaxInt64-offset {
		return math.MaxInt64
	}
	if jitter == 0 {
		return base + offset
	}
	extra := rand.Float64() * float64(base) * jitter
	if extra >= float64(math.MaxInt64-base-offset) {
		return math.MaxInt64
	}
	return base + offset + time.Duration(extra)
}

// Rule matches one class of errors. A retry rule needs a stable Name.
// Multiple causes matching the same rule share a persisted attempt budget.
// A discard rule needs only Match and Discard.
type Rule[T any] struct {
	Match    func(error) bool
	Discard  bool
	Report   bool // Report handled retries and explicit discards before dispatch.
	Name     string
	Attempts int      // includes the first failure, zero selects five
	Wait     Delay    // nil selects three seconds
	Queue    Queue[T] // optional destination for the next attempt
	Priority *int32   // nil keeps current priority
	// Handle runs on discard or exhaustion before Runner.OnStop. Success
	// consumes the job. The value is nil if argument decoding failed.
	Handle func(context.Context, pgx.Tx, *T, Stop) error
}

// Stop describes a terminal decision before it is committed.
type Stop struct {
	JobID     int64
	Attempts  int
	Rule      string
	Cause     error
	Discarded bool
}

// Runner applies the first matching rule. Keep rules immutable while polling.
// OnStop may perform short database work on discard or terminal failure.
// It runs after handler rollback, in the acknowledgement transaction.
type Runner[T any] struct {
	Queue             Queue[T]
	DispatchBatchSize int // zero selects DefaultBatchSize
	Rules             []Rule[T]
	Resume            *ResumePolicy[T]
	// Resolve runs after decoding on every attempt, before AroundPerform.
	// The transaction is nil for external jobs.
	Resolve       func(context.Context, pgx.Tx, *T) error
	AroundPerform Hook[T]
	OnStop        func(context.Context, pgx.Tx, Stop) error
}

func (r Runner[T]) validate() error {
	if r.DispatchBatchSize < 0 || r.DispatchBatchSize > math.MaxInt32 {
		return errors.New("job: invalid dispatch batch size")
	}
	if p := r.Resume; p != nil && (p.MaxResumptions < 0 || !utf8.ValidString(string(p.Queue)) || strings.ContainsRune(string(p.Queue), 0)) {
		return errors.New("job: invalid resume policy")
	}
	for i, rule := range r.Rules {
		if rule.Match == nil {
			return fmt.Errorf("job: rule %d requires Match", i)
		}
		if rule.Discard {
			if rule.Name != "" || rule.Attempts != 0 || rule.Wait != nil || rule.Queue != "" || rule.Priority != nil {
				return fmt.Errorf("job: discard rule %d has retry options", i)
			}
			continue
		}
		if !utf8.ValidString(string(rule.Queue)) || strings.ContainsRune(string(rule.Queue), 0) {
			return fmt.Errorf("job: invalid retry queue for rule %d", i)
		}
		if rule.Name == "" || !utf8.ValidString(rule.Name) || strings.ContainsRune(rule.Name, 0) || rule.Attempts < Unlimited {
			return fmt.Errorf("job: invalid retry rule %d", i)
		}
		for _, prior := range r.Rules[:i] {
			if prior.Name == rule.Name {
				return fmt.Errorf("job: duplicate retry rule %q", rule.Name)
			}
		}
	}
	return nil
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
	progress      []byte
	reportHandled bool
	action        outcome
	cause         error
	rule          string
	wait          time.Duration
	queue         string
	priority      *int32
	handle        func(context.Context, pgx.Tx, Stop) error
}

// Named failures consume only their own budget. Claims that crashed before
// finalizing consume the default budget, even for unlimited retry rules.
func (c claim) defaultAttempt() int {
	n := c.attempt
	for _, v := range c.counts {
		n -= v
	}
	return n
}

func (r Runner[T]) resolve(c claim, value *T, err error) (result resolution) {
	if err == nil {
		return resolution{}
	}
	defer func() {
		if v := recover(); v != nil {
			result = resolution{action: park, cause: errors.Join(err, fmt.Errorf("job policy panic: %v\n%s", v, debug.Stack()))}
		}
	}()
	result = resolution{action: park, cause: err}
	if err == errHookSkipped {
		return resolution{action: discard, cause: ErrAborted}
	}
	if errors.Is(err, errClaimExpired) {
		return result
	}
	for _, rule := range r.Rules {
		if !rule.Match(err) {
			continue
		}
		n := c.counts[rule.Name] + 1
		result.rule = rule.Name
		limit := rule.Attempts
		if limit == 0 {
			limit = maxAttempts
		}
		if rule.Discard || (limit != Unlimited && n >= limit) {
			result.reportHandled = rule.Discard && rule.Report
			if rule.Discard || rule.Handle != nil {
				result.action = discard
			}
			if rule.Handle != nil {
				result.handle = func(ctx context.Context, tx pgx.Tx, stop Stop) error { return rule.Handle(ctx, tx, value, stop) }
			}
			return result
		}
		wait := 3 * time.Second
		if rule.Wait != nil {
			wait = rule.Wait(n, err)
		}
		if wait < 0 {
			result.cause = errors.Join(err, errors.New("job: invalid retry delay"))
			return result
		}
		result.action = reschedule
		result.reportHandled = rule.Report
		result.wait = wait
		result.queue = string(rule.Queue)
		result.priority = rule.Priority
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
