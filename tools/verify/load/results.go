// Package load counts what the load test's client saw and compares it with fixed limits.
package load

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// The limits were set before the first measurement. Don't raise one to make a run pass.
const (
	webMemory    = 256 << 20
	workerMemory = 128 << 20
	walSize      = 64 << 20
	growth       = 20 << 20
)

// Times are in the order of the report.
var limits = []struct {
	name string
	p99  time.Duration
}{
	{"list", 100 * time.Millisecond},
	{"record", 100 * time.Millisecond},
	{"edit", 200 * time.Millisecond},
	{"create", 200 * time.Millisecond},
	{"sign-in page", 100 * time.Millisecond},
	{"sign-in", time.Second},
	{"report", time.Second},
	{"update seen by every page", 500 * time.Millisecond},
	{"job started", time.Second},
}

// Results is safe for use by several requests at once.
type Results struct {
	times    map[string][]time.Duration
	failures map[string]int
	late     map[string]int
	web      []int64
	worker   int64
	wal      int64
	mu       sync.Mutex
}

// Took adds one measurement.
func (r *Results) Took(name string, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.times == nil {
		r.times = map[string][]time.Duration{}
	}
	r.times[name] = append(r.times[name], d)
}

// Failed counts something that must never happen.
func (r *Results) Failed(what string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failures == nil {
		r.failures = map[string]int{}
	}
	r.failures[what]++
}

// Late counts a request that the client itself started late. A few are this machine's
// doing. With more than one in 1,000, the shop didn't get the load it should have.
func (r *Results) Late(when string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.late == nil {
		r.late = map[string]int{}
	}
	r.late[when]++
}

// Sizes adds a sample of both processes' memory and SQLite's write-ahead log.
func (r *Results) Sizes(web, worker, wal int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.web, r.worker, r.wal = append(r.web, web), max(r.worker, worker), max(r.wal, wal)
}

func percentile(sorted []time.Duration, p int) time.Duration {
	return sorted[(len(sorted)*p+99)/100-1]
}

func median(samples []int64) int64 {
	sorted := slices.Sorted(slices.Values(samples))
	return sorted[len(sorted)/2]
}

// Report prints every result and returns how many limits were missed.
func (r *Results) Report(out io.Writer) (missed int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	verdict := func(ok bool) string {
		if ok {
			return "ok"
		}
		missed++
		return "MISSED"
	}
	_, _ = fmt.Fprintf(&b, "%-28s %6s %8s %8s %8s %8s %8s\n", "", "count", "p50", "p95", "p99", "max", "limit")
	for _, l := range limits {
		times := slices.Sorted(slices.Values(r.times[l.name]))
		if len(times) == 0 {
			_, _ = fmt.Fprintf(&b, "%-28s %6d %s\n", l.name, 0, verdict(false))
			continue
		}
		p99 := percentile(times, 99)
		_, _ = fmt.Fprintf(&b, "%-28s %6d %8s %8s %8s %8s %8s %s\n", l.name, len(times), short(percentile(times, 50)), short(percentile(times, 95)),
			short(p99), short(times[len(times)-1]), short(l.p99), verdict(p99 <= l.p99))
	}
	size := func(name string, got, limit int64) {
		_, _ = fmt.Fprintf(&b, "%-28s %d MB, limit %d MB %s\n", name, got>>20, limit>>20, verdict(got > 0 && got <= limit))
	}
	if len(r.web) < 5 {
		_, _ = fmt.Fprintf(&b, "only %d memory samples %s\n", len(r.web), verdict(false))
	} else {
		size("web server memory", slices.Max(r.web), webMemory)
		part := len(r.web) * 2 / 5
		first, last := median(r.web[:part]), median(r.web[len(r.web)-part:])
		_, _ = fmt.Fprintf(&b, "%-28s %d MB to %d MB %s\n", "its growth", first>>20, last>>20, verdict(last <= first+min(growth, first*15/100)))
		size("worker memory", r.worker, workerMemory)
		if r.wal > 0 {
			_, _ = fmt.Fprintf(&b, "%-28s %d MB, limit %d MB %s\n", "write-ahead log", r.wal>>20, walSize>>20, verdict(r.wal <= walSize))
		}
	}
	late, all := 0, 0
	for _, times := range r.times {
		all += len(times)
	}
	for _, when := range slices.Sorted(maps.Keys(r.late)) {
		late += r.late[when]
		_, _ = fmt.Fprintf(&b, "%d times: %s\n", r.late[when], when)
	}
	if late > 0 {
		_, _ = fmt.Fprintf(&b, "%-28s %d of %d %s\n", "late client", late, all, verdict(late*1000 <= all))
	}
	for _, what := range slices.Sorted(maps.Keys(r.failures)) {
		_, _ = fmt.Fprintf(&b, "%d times: %s %s\n", r.failures[what], what, verdict(false))
	}
	_, err = io.WriteString(out, b.String())
	return missed, err
}

func short(d time.Duration) string {
	return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond))
}
