package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/record"
)

// Two readers load the same version before either saves. The first real
// write invalidates the second reader, even if its proposal is unchanged.
func TestProductRevisionHistories(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	p := inventory.Products
	type state struct {
		name        string
		id, version int64
		count       int32
	}
	observed := func(row inventory.Product) state {
		return state{id: row.ID, version: row.LockVersion, name: row.Name, count: row.InventoryCount}
	}
	for first := range 4 {
		for second := range 4 {
			draft := p.New()
			draft.Name = "Tea"
			row, err := p.Save(ctx, db, draft)
			check(t, err)
			other, err := p.Find(ctx, db, row.ID)
			check(t, err)
			want := state{id: row.ID, name: "Tea"}
			for i, proposal := range []inventory.Product{row, other} {
				mask := []int{first, second}[i]
				if mask&1 != 0 {
					proposal.Name = []string{"Mint", "Green"}[i]
				}
				if mask&2 != 0 {
					proposal.InventoryCount = int32(i + 1)
				}
				// Public fields cannot redirect a save or bypass a stale version.
				moved := proposal
				moved.ID = -1
				if _, moveErr := p.Save(ctx, db, moved); moveErr == nil || !strings.Contains(moveErr.Error(), "edited primary key") {
					t.Fatal("saved an edited key", moveErr)
				}
				proposal.LockVersion = want.version
				probe := &finderProbe{DB: db}
				saved, saveErr := p.Save(ctx, probe, proposal)
				verb := "SELECT"
				if mask != 0 {
					verb = "UPDATE"
				}
				if probe.calls != 1 || !strings.HasPrefix(probe.query, verb) {
					t.Fatalf("%d/%d reader %d: %d calls, %s", first, second, i, probe.calls, probe.query)
				}
				if want.version != 0 {
					if !errors.Is(saveErr, record.ErrStale) {
						t.Fatalf("%d/%d accepted stale proposal: %v", first, second, saveErr)
					}
					continue
				}
				check(t, saveErr)
				want.name, want.count = proposal.Name, proposal.InventoryCount
				if mask != 0 {
					want.version++
				}
				if observed(saved) != want {
					t.Fatalf("%d/%d reader %d: got %+v, want %+v", first, second, i, saved, want)
				}
			}
			got, err := p.Find(ctx, db, row.ID)
			check(t, err)
			if observed(got) != want {
				t.Fatalf("%d/%d persisted %+v, want %+v", first, second, got, want)
			}
		}
	}
}
