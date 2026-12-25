package jobrun

import (
	"strings"
	"testing"
	"time"
)

func TestDiscardOptions(t *testing.T) {
	match := func(error) bool { return true }
	same := func(r Rule) Rule { return r }
	rules := []Rule{{Match: match, Discard: true, Report: true}, {Match: match, Discard: true, Name: "gone", Wait: func(int, error) time.Duration { return 0 }}}
	if err := ValidateRules(rules[:1], same); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRules(rules, same); err == nil || !strings.HasSuffix(err.Error(), "rule 1 discards the job, so it can't set Name, Wait") {
		t.Fatal(err)
	}
}
