package sim

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestReplayAndShrink(t *testing.T) {
	draw := func(r *rand.Rand) int { return r.IntN(1000) }
	t.Setenv("GRAIL_SIM_SEED", "913")
	t.Setenv("GRAIL_SIM_RUNS", "2")
	seeds, err := Seeds()
	if err != nil || !slices.Equal(seeds, []uint64{913, 914}) {
		t.Fatal("wrong seed sequence", seeds, err)
	}
	ops := Schedule(seeds[0], 50, draw)
	replay := Schedule(seeds[0], 50, draw)
	if len(ops) != 50 || !slices.Equal(ops, replay) || slices.Equal(ops, Schedule(seeds[1], 50, draw)) {
		t.Fatal(ops, replay)
	}
	t.Setenv("GRAIL_SIM_RUNS", "0")
	if _, err := Seeds(); err == nil {
		t.Fatal("zero runs accepted")
	}
	t.Setenv("GRAIL_SIM_SEED", "invalid")
	if _, err := Seeds(); err == nil {
		t.Fatal("invalid seed accepted")
	}
	ops[3], ops[47] = -1, -2
	write := errors.New("lost write")
	check := func(trace []int) (string, error) {
		i := slices.Index(trace, -1)
		switch {
		case i >= 0 && slices.Index(trace, -2) > i:
			return "ordering", write
		case i >= 0:
			return "other", errors.New("missing second operation")
		}
		return "", nil
	}
	if err := Check(913, replay, check); err != nil {
		t.Fatal(err)
	}
	failure := Check(913, ops, check)
	if !errors.Is(failure, write) || !strings.Contains(failure.Error(), "GRAIL_SIM_SEED=913 GRAIL_SIM_RUNS=1 ordering:") || !strings.HasSuffix(failure.Error(), "reduced trace [-1 -2]") {
		t.Fatalf("wrong replay diagnostic: %v", failure)
	}
	got := Shrink(ops, func(trace []int) bool {
		i := slices.Index(trace, -1)
		return i >= 0 && slices.Index(trace, -2) > i
	})
	if !slices.Equal(got, []int{-1, -2}) || ops[3] != -1 || ops[47] != -2 {
		t.Fatal(got, ops)
	}
}

func TestModelSchedule(t *testing.T) {
	draw := func(r *rand.Rand) uint64 { return r.Uint64() }
	t.Setenv("GRAIL_SIM_LONG", "")
	normal := ModelSchedule(5, 50, draw)
	t.Setenv("GRAIL_SIM_LONG", "1")
	long := ModelSchedule(5, 50, draw)
	if len(normal) != 50 || len(long) != 100 || !slices.Equal(normal, long[:50]) || !slices.Equal(long, Schedule(5, 100, draw)) {
		t.Fatal("model seed changed")
	}
}

func TestEvery(t *testing.T) {
	var seen []string
	pass := func(ops []byte) (string, error) { seen = append(seen, string(ops)); return "", nil }
	if err := Every([]byte("ab"), 2, nil, pass); err != nil || !slices.Equal(seen, []string{"aa", "ab", "ba", "bb"}) {
		t.Fatal(seen, err)
	}
	// A 'b' needs an 'a' first, in the sequences and in the reduced one.
	possible := func(ops []byte) bool { return bytes.HasPrefix(ops, []byte("a")) }
	err := Every([]byte("ba"), 4, possible, func(ops []byte) (string, error) {
		if len(ops) > 0 && !possible(ops) {
			t.Errorf("replayed %q", ops)
		}
		if bytes.Count(ops, []byte("b")) == 2 {
			return "two", errors.New("found two")
		}
		return "", nil
	})
	if err == nil || err.Error() != "two: found two, reduced trace [97 98 98]" {
		t.Fatal(err)
	}
}
