package jobrun

import (
	"math"
	"math/rand/v2"
	"time"
)

// DefaultWait is the delay after the nth failure when nobody chose one. Five attempts take
// about six minutes, which outlasts a short outage.
func DefaultWait(n int) time.Duration {
	const jitter = .15
	// Leave room for the jitter below an hour, so that jobs which fail together still spread out.
	const longest = (time.Hour - 2*time.Second) * 100 / 115
	return Polynomial(max(1, n), jitter, longest)
}

// Polynomial grows with the fourth power of n, up to a limit. It adds jitter to that and
// then two seconds.
func Polynomial(n int, jitter float64, limit time.Duration) time.Duration {
	if n < 1 {
		return -1
	}
	// 310^4 seconds exceeds time.Duration. Saturate instead of wrapping.
	base := time.Duration(math.MaxInt64)
	if n < 310 {
		x := int64(n)
		base = time.Duration(x*x*x*x) * time.Second
	}
	return Jittered(min(base, limit), jitter, 2*time.Second)
}

// Jittered adds a random fraction of base in [0, jitter) to it, and then offset.
func Jittered(base time.Duration, jitter float64, offset time.Duration) time.Duration {
	if base < 0 || jitter < 0 || math.IsNaN(jitter) || math.IsInf(jitter, 0) {
		return -1
	}
	if base >= math.MaxInt64-offset {
		return math.MaxInt64
	}
	if jitter == 0 {
		return base + offset
	}
	// #nosec G404 -- Retry jitter spreads work across time and carries no secret.
	extra := rand.Float64() * float64(base) * jitter
	if extra >= float64(math.MaxInt64-base-offset) {
		return math.MaxInt64
	}
	return base + offset + time.Duration(extra)
}
