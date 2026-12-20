package record_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// Two editors retain independent versions. A refresh changes only the
// selected editor. Aborting an outer transaction must undo a released savepoint.
func TestEditorSchedule(t *testing.T) {
	withTallies(t, editorSchedule[record.DB], editorSchedule[sqlite.DB])
}

type editorOp struct{ actor, command int }

func editorSchedule[D any](t *testing.T, s record.StoreFor[tally, D], db D, begin func(D, func(D) error) error) {
	seeds, err := sim.Seeds()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	hits := arel.Column[*tally, int64]("hits")
	replay := func(trace []editorOp) (string, error) {
		invariant := ""
		err := begin(db, func(tx D) error {
			want := tally{ID: 1, Version: 1}
			seen := [2]int64{1, 1}
			for i, op := range trace {
				version := seen[op.actor]
				switch op.command {
				case 0:
					seen[op.actor] = want.Version
				default:
					delta := int64(op.actor + 1)
					writeErr := begin(tx, func(sp D) error {
						_, updateErr := s.Update(ctx, sp, []any{1, version}, hits.Set(want.Hits+delta))
						if updateErr == nil && op.command == 1 {
							return errAbortScope
						}
						return updateErr
					})
					var expected error
					switch {
					case version != want.Version:
						expected = record.ErrStale
					case op.command == 1:
						expected = errAbortScope
					default:
						want.Hits += delta
						want.Version++
						seen[op.actor] = want.Version
					}
					if expected == nil && writeErr != nil || expected != nil && !errtree.Only(writeErr, expected) {
						invariant = "write"
						return fmt.Errorf("step %d editor %d got %s want %s", i, op.actor, fmt.Sprint(writeErr), fmt.Sprint(expected))
					}
				}
				row, readErr := s.Find(ctx, tx, 1)
				if readErr != nil {
					return readErr
				}
				if row.Hits != want.Hits || row.Version != want.Version {
					invariant = "state"
					return fmt.Errorf("step %d got %+v want %+v", i, row, want)
				}
			}
			return errAbortScope
		})
		if err == nil {
			return "transaction", errors.New("outer transaction dropped its abort")
		}
		if !errtree.Only(err, errAbortScope) {
			if invariant == "" {
				invariant = "transaction"
			}
			return invariant, err
		}
		row, err := s.Find(ctx, db, 1)
		if err != nil {
			return "read", err
		}
		if row.Version != 1 || row.Hits != 0 || row.Updated != nil {
			return "rollback", fmt.Errorf("persisted %+v", row)
		}
		return "", nil
	}
	for _, seed := range seeds {
		ops := sim.ModelSchedule(seed, 50, func(r *rand.Rand) editorOp { return editorOp{r.IntN(2), r.IntN(4)} })
		if err := sim.Check(seed, ops, replay); err != nil {
			t.Fatal(err)
		}
	}
}
