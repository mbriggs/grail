package jobrun

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDiscardOptions(t *testing.T) {
	match := func(error) bool { return true }
	rules := []Rule{{Match: match, Discard: true, Report: true}, {Match: match, Discard: true, Name: "gone", Wait: func(int, error) time.Duration { return 0 }}}
	if err := ValidateRules(rules[:1]); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRules(rules); err == nil || !strings.HasSuffix(err.Error(), "rule 1 discards the job, so it can't set Name, Wait") {
		t.Fatal(err)
	}
}

// A last attempt that expired is final. Joined to another failure, that one decides.
func TestExpiredWithFailure(t *testing.T) {
	offline := errors.New("offline")
	policy := Policy{Rules: []Rule{{Match: func(err error) bool { return errors.Is(err, offline) }, Discard: true}}}
	if d := policy.Resolve(Try{Attempt: 1}, ErrClaimExpired); d.Retry || d.Discard {
		t.Errorf("alone: %+v", d)
	}
	if d := policy.Resolve(Try{Attempt: 1}, errors.Join(ErrClaimExpired, offline)); !d.Discard {
		t.Errorf("joined: %+v", d)
	}
}
