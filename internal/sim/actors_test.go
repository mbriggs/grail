package sim

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestMain(m *testing.M) { os.Exit(testcases.Run(m, nil)) }
func TestActors(t *testing.T) {
	var completed atomic.Int32
	fault := errors.New("injected lost reply")
	a := Actors{
		Before: func(_ context.Context, s Step) error {
			if s.Round == 1 && s.Actor == 2 {
				return fault
			}
			return nil
		},
		Do: func(context.Context, Step) error { completed.Add(1); return nil },
		Invariant: func(_ context.Context, round int) error {
			if completed.Load() != 4 || round != 0 {
				t.Fatal(round)
			}
			return nil
		},
	}
	err := a.Run(t.Context(), 42, 4, 3)
	if !errors.Is(err, fault) || !strings.Contains(err.Error(), "actor=2") || completed.Load() != 7 {
		t.Fatal(err)
	}
	if a.Run(t.Context(), 0, 0, 0) == nil {
		t.Fatal("empty plan")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(a.Run(ctx, 0, 1, 1), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}

func TestActorReduction(t *testing.T) {
	var opens, closes int
	fault := errors.New("connection lost")
	err := CheckActors(t.Context(), 42, 2, 8, func() (Actors, func()) {
		opens++
		return Actors{Do: func(_ context.Context, step Step) error {
			if step.Round == 1 && step.Actor == 0 {
				return fault
			}
			return nil
		}}, func() { closes++ }
	}, func(error) string { return "lost reply" })
	if !errors.Is(err, fault) || opens < 2 || opens != closes || !strings.Contains(err.Error(), "reduced trace [[") || strings.Count(err.Error(), "] [") != 1 {
		t.Fatal(err, opens, closes)
	}
}
