package querylog

import (
	"fmt"
	"slices"
	"sync"
	"testing"
)

func TestConcurrentDrain(t *testing.T) {
	const writers = 8
	var log Log
	var wg sync.WaitGroup
	var want []string
	for i := range writers {
		statement := fmt.Sprintf("SELECT %d", i)
		want = append(want, statement)
		wg.Go(func() { log.Add(statement) })
	}
	got := log.Take()
	wg.Wait()
	got = append(got, log.Take()...)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("drains recorded %v, want each of %v once", got, want)
	}
}

func TestQueryBudget(t *testing.T) {
	var log Log
	count := Counter(t, log.Take)
	log.Add("BEGIN")
	log.Add("COMMIT")
	if n := count(2); n != 2 {
		t.Fatalf("counted %d statements", n)
	}
	if n := count(0); n != 0 {
		t.Fatalf("budget reused %d statements from the last check", n)
	}
}
