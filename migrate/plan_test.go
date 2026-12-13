package migrate

import (
	"fmt"
	"math/bits"
	"reflect"
	"slices"
	"testing"
)

// A bit set denotes an applied version. Use sparse version numbers so
// arithmetic on version numbers cannot stand in for the history order.
func TestPlanHistories(t *testing.T) {
	t.Parallel()
	versions := []Version{1, 4, 6, 11, 19, 22}
	for mask := 0; mask < 1<<len(versions); mask++ {
		files := make([]Status, len(versions))
		for i, v := range versions {
			files[i] = Status{Version: v, Path: "migration.sql", Applied: mask&(1<<i) != 0}
		}

		for n, v := range append([]Version{0}, versions...) {
			t.Run(fmt.Sprintf("applied_%06b/to_%d", mask, v), func(t *testing.T) {
				checkTargetHistory(t, files, mask, n, v)
			})
		}

		for steps := 1; steps <= len(files)+1; steps++ {
			for _, op := range []action{forward, rollback, redo} {
				name := fmt.Sprintf("applied_%06b/operation_%d/steps_%d", mask, op, steps)
				t.Run(name, func(t *testing.T) {
					checkPlanHistory(t, versions, files, mask, steps, op)
				})
			}
		}
	}
}

// Rails MigrationContext#migrate picks one direction. Applied bits above
// the target mean a down run. Earlier gaps survive that run.
func checkTargetHistory(t *testing.T, files []Status, mask, n int, v Version) {
	initial := slices.Clone(files)
	changes, err := planChanges(files, request{action: target, version: v})
	if err != nil || !slices.Equal(files, initial) {
		t.Fatalf("mutated history or error %v", err)
	}
	through := (1 << n) - 1
	remaining := mask &^ through
	downward := remaining != 0
	if !downward {
		remaining = through &^ mask
	}
	for _, c := range changes {
		if remaining == 0 {
			t.Fatalf("unexpected extra change %+v", c)
		}
		i := bits.TrailingZeros(uint(remaining))
		if downward {
			i = bits.Len(uint(remaining)) - 1
		}
		if c.down != downward || c.file.Version != initial[i].Version {
			t.Fatalf("got %+v, want version %d down=%t", c, initial[i].Version, downward)
		}
		remaining &^= 1 << i
	}
	if remaining != 0 {
		t.Fatalf("missing changes for %06b", remaining)
	}
}

func checkPlanHistory(t *testing.T, versions []Version, files []Status, mask, steps int, op action) {
	initial := slices.Clone(files)
	changes, err := planChanges(files, request{action: op, steps: steps})
	if err != nil || !reflect.DeepEqual(files, initial) {
		t.Fatalf("mask=%b op=%d steps=%d mutated history or error %v", mask, op, steps, err)
	}
	var want []Version
	state := mask
	if op != forward {
		for range min(steps, bits.OnesCount(uint(mask))) {
			i := bits.Len(uint(state)) - 1
			want = append(want, -versions[i])
			state &^= 1 << i
		}
	}
	if op != rollback {
		missing := (1<<len(files) - 1) &^ state
		for missing != 0 && (op == redo || len(want) < steps) {
			want = append(want, versions[bits.TrailingZeros(uint(missing))])
			missing &= missing - 1
		}
	}
	var got []Version
	for _, c := range changes {
		v := c.file.Version
		if c.down {
			v = -v
		}
		got = append(got, v)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("mask=%b op=%d steps=%d got %v want %v", mask, op, steps, got, want)
	}
}
