// Package querylog records SQL and checks query budgets for test database adapters.
package querylog

import (
	"strings"
	"sync"
	"testing"
)

// Count drains the statement log. Supply one optional maximum to
// enforce a budget and print the statements when it is exceeded.
type Count func(maxQueries ...int) int64

func Counter(t testing.TB, take func() []string) Count {
	return func(maxQueries ...int) int64 {
		t.Helper()
		if len(maxQueries) > 1 {
			t.Fatal("testdb: expected at most one query budget")
		}
		queries := take()
		if len(maxQueries) == 1 && len(queries) > maxQueries[0] {
			t.Errorf("testdb: %d queries exceed budget of %d\n%s", len(queries), maxQueries[0], strings.Join(queries, "\n"))
		}
		return int64(len(queries))
	}
}

type Log struct {
	queries []string
	mu      sync.Mutex
}

func (log *Log) Add(query string) {
	log.mu.Lock()
	log.queries = append(log.queries, query)
	log.mu.Unlock()
}

func (log *Log) Take() []string {
	log.mu.Lock()
	queries := log.queries
	log.queries = nil
	log.mu.Unlock()
	return queries
}
