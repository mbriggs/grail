package jobrun

import (
	"errors"
	"math"
)

// MaxPages makes a continuously replenished queue yield to its caller.
const MaxPages = 65536
const MaxDrainPolls = 1 << 20

var ErrWorkLimit = errors.New("job: work limit exhausted")
var ErrBatchCounts = errors.New("job: invalid stored batch counts")

func CheckCounts(total, pending, completed, failed int64) error {
	if total < 0 || pending < 0 || completed < 0 || failed < 0 || pending > total || failed > total-pending || completed != total-pending-failed {
		return ErrBatchCounts
	}

	return nil
}

func NextAttempt(previous int) (int, error) {
	if previous < 0 || previous == math.MaxInt {
		return 0, ErrInvalidPayload
	}
	return previous + 1, nil
}
