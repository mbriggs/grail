package testcases

import "testing"

func TestSoakLimits(t *testing.T) {
	base := sample{goroutines: 12, files: 16, heap: 8 << 20, committed: 32 << 20, rss: 64 << 20}
	limit := sample{goroutines: 17, files: 22, heap: 40 << 20, committed: 288 << 20, rss: 320 << 20}
	for _, race := range []bool{false, true} {
		check := func(s sample, want string) {
			t.Helper()
			if got := s.exceeded(base, race); got != want {
				t.Errorf("race=%t sample=%+v: got %q, want %q", race, s, got, want)
			}
		}
		check(limit, "")
		check(sample{goroutines: limit.goroutines + 1}, "goroutines")
		check(sample{files: limit.files + 1}, "descriptors")
		check(sample{heap: limit.heap + 1}, "live heap")
		check(sample{committed: limit.committed + 1}, "Go runtime memory")
		growth := sample{rss: limit.rss + 1}
		if race {
			check(growth, "")
		} else {
			check(growth, "resident memory")
		}
	}
}
