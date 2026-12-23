//go:build !unix

package main

import (
	"testing"
	"time"
)

var processStart = time.Now()

// cpuTime falls back to elapsed time, which is never less for one goroutine.
func cpuTime(t *testing.T) time.Duration {
	t.Helper()
	return time.Since(processStart)
}
