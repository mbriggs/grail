package sim

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
)

// Step identifies a goroutine and its operation within one barrier round.
type Step struct{ Actor, Round int }

// Actors starts one goroutine per actor per round. A seed fixes the launch
// order. The runtime chooses the interleaving between the two barriers.
// Hooks can install a driver fault before the operation, or coordinate
// faults inside it. Invariants observe only quiescent state.
type Actors struct {
	Before    func(context.Context, Step) error
	Do        func(context.Context, Step) error
	Invariant func(context.Context, int) error
}

// Replay runs a bounded contention scenario with the configured starting seed.
// Long-running model tests iterate Seeds separately on fresh fixtures.
func (a Actors) Replay(ctx context.Context, width, rounds int) error {
	seeds, err := Seeds()
	if err != nil {
		return err
	}
	return a.Run(ctx, seeds[0], width, rounds)
}

func (a Actors) Run(ctx context.Context, seed uint64, width, rounds int) error {
	if width < 1 || rounds < 1 || a.Do == nil {
		return fmt.Errorf("invalid actor plan %dx%d", width, rounds)
	}
	//nolint:gosec // Reproducible test permutations.
	rng := rand.New(rand.NewPCG(seed, 23))
	for round := range rounds {
		order := rng.Perm(width)
		if err := a.round(ctx, round, order); err != nil {
			return fmt.Errorf("GRAIL_SIM_SEED=%d round=%d actors=%v: %w", seed, round, order, err)
		}
	}
	return nil
}
func (a Actors) round(ctx context.Context, round int, order []int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	start := make(chan struct{})
	failures := make([]error, len(order))
	var wg sync.WaitGroup
	for i, id := range order {
		wg.Go(func() {
			<-start
			step := Step{id, round}
			if a.Before != nil {
				failures[i] = a.Before(ctx, step)
			}
			if failures[i] == nil {
				failures[i] = a.Do(ctx, step)
			}
		})
	}
	close(start)
	wg.Wait()
	for i, err := range failures {
		if err != nil {
			return fmt.Errorf("actor=%d: %w", order[i], err)
		}
	}
	if a.Invariant != nil {
		return a.Invariant(ctx, round)
	}
	return ctx.Err()
}

// CheckActors replays failing barrier schedules against a fresh fixture per
// attempt. The returned cleanup releases the fixture before the next replay.
// Keep invariant names stable even when their diagnostic details vary.
func CheckActors(ctx context.Context, seed uint64, width, rounds int, fresh func() (Actors, func()), classify func(error) string) error {
	if width < 1 || rounds < 1 {
		return fmt.Errorf("invalid actor plan %dx%d", width, rounds)
	}
	//nolint:gosec // Reproducible test permutations.
	rng := rand.New(rand.NewPCG(seed, 23))
	plan := make([][]int, rounds)
	for i := range plan {
		plan[i] = rng.Perm(width)
	}
	return Check(seed, plan, func(schedule [][]int) (string, error) {
		a, cleanup := fresh()
		defer cleanup()
		for i, order := range schedule {
			if err := a.round(ctx, i, order); err != nil {
				return classify(err), fmt.Errorf("round=%d: %w", i, err)
			}
		}
		return "", nil
	})
}
