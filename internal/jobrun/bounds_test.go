package jobrun

import (
	"errors"
	"math"
	"testing"
)

func TestTransitionLimits(t *testing.T) {
	if !errors.Is(CheckCounts(3, 2, 1, 1), ErrBatchCounts) || CheckCounts(3, 1, 1, 1) != nil {
		t.Fatal("unbalanced batch")
	}
	if _, err := NextAttempt(math.MaxInt); !errors.Is(err, ErrInvalidPayload) {
		t.Fatal(err)
	}
	if n, err := NextAttempt(1); n != 2 || err != nil {
		t.Fatal(n, err)
	}
}
