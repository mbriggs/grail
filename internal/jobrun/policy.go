package jobrun

import (
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/report"
)

const Unlimited = -1
const DefaultAttempts = 5

// Rule contains the parts of a retry rule independent of the payload
// and transaction types. The caller keeps the typed terminal callback.
type Rule struct {
	Match                       func(error) bool
	Wait                        func(int, error) time.Duration
	Priority                    *int32
	Name, Queue                 string
	Attempts                    int
	Discard, Report, HasHandler bool
}

func ValidateRules[R any](rules []R, policy func(R) Rule) error {
	valid := func(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }
	for i, v := range rules {
		r := policy(v)
		if r.Match == nil {
			return fmt.Errorf("rule %d needs a Match", i)
		}
		if r.Discard {
			if set := r.retryOptions(); len(set) > 0 {
				return fmt.Errorf("rule %d discards the job, so it can't set %s", i, strings.Join(set, ", "))
			}
			continue
		}
		if !ValidOverride(r.Queue) {
			return fmt.Errorf("rule %d has an invalid queue %q", i, r.Queue)
		}
		if r.Name == "" || !valid(r.Name) {
			return fmt.Errorf("retry rule %d needs a Name, which counts its attempts", i)
		}
		if r.Attempts < Unlimited {
			return fmt.Errorf("retry rule %q can't have %d attempts", r.Name, r.Attempts)
		}
		for _, prior := range rules[:i] {
			if policy(prior).Name == r.Name {
				return fmt.Errorf("two retry rules are named %q", r.Name)
			}
		}
	}
	return nil
}

func DefaultAttempt(attempt int, counts map[string]int) int {
	for _, n := range counts {
		attempt -= n
	}
	return attempt
}

type Decision struct {
	Cause                  error
	Priority               *int32
	Name, Queue            string
	Progress               []byte
	Kept                   []byte // Progress to store with a job that fails or waits.
	Wait                   time.Duration
	Index                  int // -1 unless a terminal handler must run
	Retry, Discard, Report bool
	Deferred               bool // A Retry that doesn't count this attempt.
}

// Decide returns false for an unmatched error. Each engine supplies its
// own fallback for unclassified failures and expired claims.
func Decide[R any](rules []R, policy func(R) Rule, counts map[string]int, cause error) (d Decision, matched bool) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			d = Decision{Index: -1, Cause: errors.Join(cause, fmt.Errorf("job policy panic: %w", &report.Panic{Value: v, Stack: debug.Stack()}))}
			matched = true
		}
	}()
	d = Decision{Index: -1, Cause: cause}
	for i, v := range rules {
		rule := policy(v)
		if !rule.Match(cause) {
			continue
		}
		d.Name = rule.Name
		n, err := NextAttempt(counts[rule.Name])
		if err != nil {
			d.Cause = errors.Join(cause, err)
			return d, true
		}
		limit := rule.Attempts
		if limit == 0 {
			limit = DefaultAttempts
		}
		if rule.Discard || limit != Unlimited && n >= limit {
			d.Report = rule.Discard && rule.Report
			d.Discard = rule.Discard || rule.HasHandler
			if rule.HasHandler {
				d.Index = i
			}
			return d, true
		}
		wait := 3 * time.Second
		if rule.Wait != nil {
			wait = rule.Wait(n, cause)
		}
		if wait < 0 {
			d.Cause = errors.Join(cause, errors.New("job: invalid retry delay"))
			return d, true
		}
		d.Retry = true
		d.Report = rule.Report
		d.Wait = wait
		d.Queue = rule.Queue
		d.Priority = rule.Priority
		return d, true
	}
	return d, false
}

// retryOptions names the fields that only a retry uses.
func (r Rule) retryOptions() []string {
	var set []string
	for _, option := range []struct {
		name string
		set  bool
	}{{"Name", r.Name != ""}, {"Attempts", r.Attempts != 0}, {"Wait", r.Wait != nil}, {"Queue", r.Queue != ""}, {"Priority", r.Priority != nil}} {
		if option.set {
			set = append(set, option.name)
		}
	}
	return set
}
