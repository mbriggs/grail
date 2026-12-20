package cache_test

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testdb"
)

type cacheOp struct {
	actor, key, version, command int
}

// Both adapters replay the same operations. The two clients never share a
// local request cache, so every invariant is checked through another reader.
func TestVersionSchedule(t *testing.T) {
	seeds, err := sim.Seeds()
	if err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, clients [2]func() cache.Local) {
		for _, seed := range seeds {
			ops := sim.Schedule(seed, 50, func(r *rand.Rand) cacheOp {
				return cacheOp{r.IntN(2), r.IntN(3), r.IntN(2), r.IntN(4)}
			})
			versionSchedule(t, seed, ops, clients)
		}
	}
	t.Run("SQLite", func(t *testing.T) {
		a, b := sqliteStores(t)
		run(t, [2]func() cache.Local{a.Local, b.Local})
	})
	t.Run("Postgres", func(t *testing.T) {
		db := testdb.Postgres(t, cache.Migrations())
		p := cache.Postgres{DB: db}
		run(t, [2]func() cache.Local{p.Local, p.Local})
	})
}

func versionSchedule(t *testing.T, seed uint64, ops []cacheOp, clients [2]func() cache.Local) {
	ctx := t.Context()
	trial := 0
	replay := func(trace []cacheOp) (string, error) {
		trial++
		type entry struct{ version, value string }
		model := map[string]entry{}
		keys := []string{"first", "second", "third"}
		versions := []string{"one", "two"}
		for i := range keys {
			keys[i] = fmt.Sprintf("seed%d-trial%d-%s", seed, trial, keys[i])
		}
		for step, op := range trace {
			actor := op.actor
			key, version := keys[op.key], versions[op.version]
			writer := clients[actor]()
			switch op.command {
			case 0:
				found, err := writer.Delete(ctx, key)
				_, present := model[key]
				if err != nil {
					return "delete error", fmt.Errorf("step %d delete %q: %w", step, key, err)
				}
				if found != present {
					return "delete", fmt.Errorf("step %d delete %q: found %v, want %v", step, key, found, present)
				}
				delete(model, key)
			default:
				value := fmt.Sprintf("actor %d step %d", actor, step)
				if err := writer.WithVersion(version).Set(ctx, key, []byte(value), 0); err != nil {
					return "write", fmt.Errorf("step %d: %w", step, err)
				}
				model[key] = entry{version, value}
			}
			for _, revision := range versions {
				reader := clients[1-actor]().WithVersion(revision)
				for _, k := range keys {
					got, ok, err := reader.Get(ctx, k)
					want := model[k]
					if err != nil {
						return "read error", fmt.Errorf("step %d read %q: %w", step, k, err)
					}
					if ok != (want.version == revision) || ok && string(got) != want.value {
						return "version", fmt.Errorf("step %d key %q version %q: %q found %v, want %+v", step, k, revision, got, ok, want)
					}
				}
			}
		}
		return "", nil
	}
	failed, err := replay(ops)
	if err == nil {
		return
	}
	minimal := sim.Shrink(ops, func(trace []cacheOp) bool {
		invariant, _ := replay(trace)
		return invariant == failed
	})
	t.Fatalf("GRAIL_SIM_SEED=%d: %v; reduced %s trace: %+v", seed, err, failed, minimal)
}
