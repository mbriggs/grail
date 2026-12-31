package jobrun

import (
	"math"
	"testing"
	"time"
)

func TestDefaultWait(t *testing.T) {
	for n, least := range map[int]time.Duration{0: 3 * time.Second, 1: 3 * time.Second, 2: 18 * time.Second, 7: 2403 * time.Second, 8: 3130 * time.Second, math.MaxInt: 3130 * time.Second} {
		if got, most := DefaultWait(n), min(time.Hour, least+least*15/100+time.Second); got < least || got > most {
			t.Errorf("after failure %d: %s, want %s to %s", n, got, least, most)
		}
	}
}
