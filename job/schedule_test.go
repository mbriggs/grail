//go:build !grail_sqlite

package job

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestLeaseSchedule(t *testing.T) {
	seeds, err := sim.Seeds()
	check(t, err)
	db := testdb.Postgres(t, Migrations())
	for _, seed := range seeds {
		trace := string(sim.ModelSchedule(seed, 50, func(r *rand.Rand) byte { return "PYRE"[r.IntN(4)] }))
		if !t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			t.Logf("GRAIL_SIM_SEED=%d trace=%s", seed, trace)
			ctx := t.Context()
			tx, err := db.Begin(ctx)
			check(t, err)
			defer testdb.RollbackContext(ctx, t, tx)
			checkLeaseHistory(t, ctx, tx, trace)
		}) {
			return
		}
	}
}
