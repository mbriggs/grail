package cache_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

type refreshLoad struct {
	finish chan error // A nil error lets the loader return its value.
	done   chan error
	value  string
}

// Try every short order of two refreshes of one entry, whose loaders start and finish
// separately, with writes, deletions, pruning and an expired lease in between.
func TestEveryRefreshOrder(t *testing.T) {
	t.Parallel()
	failed := errors.New("loader failed")
	run := func(t *testing.T, store cache.Store, expire string) {
		trial := 0
		start := func(ctx context.Context, key, value string) (*refreshLoad, error) {
			l := &refreshLoad{finish: make(chan error, 1), done: make(chan error, 1), value: value}
			started := make(chan struct{})
			go func() {
				_, err := store.Fetch(ctx, key, cache.FetchOptions{Force: true}, func(context.Context) ([]byte, error) {
					close(started)
					return []byte(value), <-l.finish
				})
				l.done <- err
			}()
			select {
			case <-started:
				return l, nil
			case err := <-l.done:
				return nil, fmt.Errorf("refresh ended before its loader ran: %w", err)
			}
		}
		// Digits start a loader. F and X let the oldest running loader finish or fail, f and x the newest.
		replay := func(ops []byte) (kind string, err error) {
			// For each order, since a busy machine can take minutes for all of them.
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			trial++
			key := fmt.Sprintf("every-%d", trial)
			var running []*refreshLoad
			defer func() {
				for _, l := range running {
					l.finish <- failed
					if ended := <-l.done; err == nil && !errors.Is(ended, failed) {
						kind, err = "cleanup", ended
					}
				}
			}()
			var owner *refreshLoad
			live, present, want := false, false, ""
			for i, op := range ops {
				switch op {
				case 'S':
					l, err := start(ctx, key, fmt.Sprintf("load %d", i))
					if err != nil {
						return "start", fmt.Errorf("step %d: %w", i, err)
					}
					running = append(running, l)
					owner, live = l, true
				case 'F', 'X', 'f', 'x':
					at := 0
					if op == 'f' || op == 'x' {
						at = len(running) - 1
					}
					l := running[at]
					running = append(running[:at:at], running[at+1:]...)
					var outcome error
					if op == 'X' || op == 'x' {
						outcome = failed
					}
					l.finish <- outcome
					if err := <-l.done; !errors.Is(err, outcome) {
						return "finish", fmt.Errorf("step %d: %w", i, err)
					}
					if owner == l {
						owner, live = nil, false
						if outcome == nil {
							present, want = true, l.value
						}
					}
				case 'E':
					if _, err := store.DB.Exec(ctx, expire, []byte("\x00"+key)); err != nil {
						return "expire", err
					}
					live = false
				case 'W':
					want, present, owner, live = fmt.Sprintf("write %d", i), true, nil, false
					if err := store.Set(ctx, key, []byte(want), 0); err != nil {
						return "write", err
					}
				case 'D':
					if _, err := store.Delete(ctx, key); err != nil {
						return "delete", err
					}
					present, owner, live = false, nil, false
				case 'P':
					// An entry without a value goes, unless a loader holds it.
					if _, err := store.Prune(ctx, cache.Limits{}, 1000); err != nil {
						return "prune", err
					}
					if !live && !present {
						owner = nil
					}
				}
				got, found, err := store.Get(ctx, key)
				if err != nil || found != present || found && string(got) != want {
					return "value", fmt.Errorf("step %d of %q: %q found %t, want %q found %t: %w", i, ops, got, found, want, present, err)
				}
			}
			return "", nil
		}
		// A second refresh waits while the first holds its lease, so start one only when it can run.
		possible := func(ops []byte) bool {
			running, owner, live, next := []int{}, 0, false, 0
			for _, op := range ops {
				switch op {
				case 'S':
					if live || len(running) == 2 {
						return false
					}
					next++
					running, owner, live = append(running, next), next, true
				case 'F', 'X', 'f', 'x':
					if len(running) == 0 || (op == 'f' || op == 'x') && len(running) == 1 {
						return false
					}
					at := 0
					if op == 'f' || op == 'x' {
						at = 1
					}
					if running[at] == owner {
						live = false
					}
					running = append(running[:at:at], running[at+1:]...)
				case 'E':
					if !live {
						return false
					}
					live = false
				case 'W', 'D':
					live, owner = false, 0
				}
			}
			return true
		}
		begun := time.Now()
		if err := sim.Every([]byte("SFXfxEWDP"), 5, possible, replay); err != nil {
			t.Fatal(err)
		}
		t.Log(trial, time.Since(begun))
	}
	testcases.RunEngines(t, func(t *testing.T) {
		run(t, cache.Store{DB: pg.Wrap(testdb.Postgres(t, cache.Migrations()))}, "UPDATE grail_cache.entries SET refresh_until=now() WHERE key=$1 AND refresh_token IS NOT NULL")
	}, func(t *testing.T) {
		store, _ := sqliteStores(t)
		run(t, store, "UPDATE grail_cache_entries SET refresh_until=0 WHERE key=? AND refresh_token IS NOT NULL")
	})
}
