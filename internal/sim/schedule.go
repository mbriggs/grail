// Package sim generates reproducible operation sequences for model tests.
package sim

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
)

// Seeds selects one reproducible schedule by default. Nightly jobs can
// advance from that seed without rebuilding or restarting the test binary.
func Seeds() ([]uint64, error) {
	seed, count := uint64(1), uint64(1)
	if value, ok := os.LookupEnv("GRAIL_SIM_SEED"); ok {
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("GRAIL_SIM_SEED: %w", err)
		}
		seed = n
	}
	if value, ok := os.LookupEnv("GRAIL_SIM_RUNS"); ok {
		n, err := strconv.ParseUint(value, 10, 16)
		if err != nil || n == 0 {
			return nil, fmt.Errorf("GRAIL_SIM_RUNS must be between 1 and 65535")
		}
		count = n
	}
	seeds := make([]uint64, count)
	for i := range count {
		seeds[i] = seed + i
	}
	return seeds, nil
}

// ModelSchedule doubles the operation count during discovery and seed replay.
// Keep fixed-size data generators independent of the model workload.
func ModelSchedule[T any](seed uint64, steps int, draw func(*rand.Rand) T) []T {
	if os.Getenv("GRAIL_SIM_LONG") == "1" {
		steps *= 2
	}
	return Schedule(seed, steps, draw)
}

// Schedule draws independent operations from a deterministic stream.
func Schedule[T any](seed uint64, steps int, draw func(*rand.Rand) T) []T {
	//nolint:gosec // Model tests need a repeatable sequence.
	rng := rand.New(rand.NewPCG(seed, 17))
	ops := make([]T, steps)
	for i := range ops {
		ops[i] = draw(rng)
	}
	return ops
}

// Check replays a schedule and reduces a failure to the same invariant.
// Each replay starts from clean state and reports a stable invariant name
// separately from its step-specific error.
func Check[T any](seed uint64, ops []T, replay func([]T) (string, error)) error {
	invariant, err := replay(ops)
	if err == nil {
		return nil
	}
	short := Shrink(ops, func(candidate []T) bool {
		kind, failure := replay(candidate)
		return failure != nil && kind == invariant
	})
	return fmt.Errorf("GRAIL_SIM_SEED=%d GRAIL_SIM_RUNS=1 %s: %w, reduced trace %+v", seed, invariant, err, short)
}

// Shrink removes contiguous chunks, then individual operations until no
// single deletion reproduces the failure. Each replay must start clean.
func Shrink[T any](ops []T, reproduces func([]T) bool) []T {
	result := slices.Clone(ops)
	for width := len(result); width > 0; width /= 2 {
		for i := 0; i+width <= len(result); {
			candidate := slices.Concat(result[:i], result[i+width:])
			if reproduces(candidate) {
				result = candidate
				i = 0
			} else {
				i += width
			}
		}
	}
	return result
}

// Every replays all sequences of the given length and reduces the first failure.
// Replay checks each step, so the shorter sequences are covered too. Possible, if
// set, skips a sequence once its last operation has nothing to act on.
func Every[T any](ops []T, length int, possible func([]T) bool, replay func([]T) (string, error)) error {
	prefix := make([]T, 0, length)
	var visit func() error
	visit = func() error {
		if len(prefix) == length {
			invariant, err := replay(prefix)
			if err == nil {
				return nil
			}
			short := Shrink(prefix, func(candidate []T) bool {
				for i := range candidate {
					if possible != nil && !possible(candidate[:i+1]) {
						return false
					}
				}
				kind, failure := replay(candidate)
				return failure != nil && kind == invariant
			})
			return fmt.Errorf("%s: %w, reduced trace %+v", invariant, err, short)
		}
		for _, op := range ops {
			prefix = append(prefix, op)
			if possible == nil || possible(prefix) {
				if err := visit(); err != nil {
					return err
				}
			}
			prefix = prefix[:len(prefix)-1]
		}
		return nil
	}
	return visit()
}
