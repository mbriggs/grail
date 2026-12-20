package migrate_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/bits"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
)

type migrationOp struct {
	command        string
	version, count int
}

func TestSQLiteMigrationSchedule(t *testing.T) {
	r := sqliteRunner(t, nil)
	r.Sources = nil
	must(t, r.Initialize(t.Context()))
	db, err := sqlitefile.OpenExisting(r.SQLitePath, true)
	must(t, err)
	defer testcases.Close(t, db)
	migrationSchedule(t, r, func(history, mask, writes *int) error {
		return db.QueryRowContext(t.Context(), migrationState).Scan(history, mask, writes)
	})
}

// Versions 1, 2, 4 and 8 encode a set. Independently read the runner's
// bookkeeping, the migration effects and the number of committed scripts.
// A redo that skipped both scripts would leave the first two unchanged.
const migrationState = `SELECT
 (SELECT coalesce(sum(CAST(version AS integer)),0) FROM schema_migrations),
 mask, writes FROM migration_probe`

func migrationSchedule(t *testing.T, r migrate.Runner, read func(*int, *int, *int) error) {
	ctx := t.Context()
	must(t, r.Seed(ctx, `CREATE TABLE migration_probe (mask INTEGER NOT NULL, writes INTEGER NOT NULL CONSTRAINT schedule_guard CHECK(writes >= 0));
 INSERT INTO migration_probe VALUES (0,0);`))
	files := fstest.MapFS{}
	broken := fstest.MapFS{}
	for _, v := range []int{1, 2, 4, 8} {
		name := fmt.Sprintf("%d_change_%d.sql", v, v)
		up := fmt.Sprintf("UPDATE migration_probe SET mask = mask + %d, writes = writes + 1;", v)
		down := fmt.Sprintf("UPDATE migration_probe SET mask = mask - %d, writes = writes + 1;", v)
		files[name] = sql(up + split + down)
		const fail = "UPDATE migration_probe SET writes = -1;"
		broken[name] = sql(up + fail + split + down + fail)
	}
	replay := func(ops []migrationOp) (string, error) {
		if err := r.Seed(ctx, "DELETE FROM schema_migrations; UPDATE migration_probe SET mask = 0, writes = 0;"); err != nil {
			return "reset", err
		}
		var mask, writes int
		for step, op := range ops {
			next, delta := op.next(mask)
			if err := op.apply(ctx, r, files, broken); err != nil {
				return "execute " + op.command, fmt.Errorf("step %d %+v: %w", step, op, err)
			}
			mask, writes = next, writes+delta
			var history, effects, commits int
			if err := read(&history, &effects, &commits); err != nil {
				return "inspect", err
			}
			if history != mask || effects != mask || commits != writes {
				return "commit", fmt.Errorf("step %d %+v: history %04b effects %04b commits %d, want %04b and %d commits", step, op, history, effects, commits, mask, writes)
			}
		}
		return "", nil
	}
	// Distinguish a redo from a no-op and force both directions of a
	// progress failure, even when running just one seed.
	if kind, err := replay([]migrationOp{
		{"forward", 1, 1}, {"retry", 1, 1}, {"progress", 1, 1}, {"progress", 1, 1},
		{"abort", 1, 1}, {"cancel", 4, 1},
	}); err != nil {
		t.Fatalf("migration %s: %v", kind, err)
	}
	seeds, err := sim.Seeds()
	must(t, err)
	commands := []string{"up", "down", "to", "forward", "rollback", "redo", "retry", "cancel", "abort", "progress"}
	for _, seed := range seeds {
		ops := sim.ModelSchedule(seed, 50, func(r *rand.Rand) migrationOp {
			return migrationOp{commands[r.IntN(len(commands))], 1 << r.IntN(4), 1 + r.IntN(4)}
		})
		must(t, sim.Check(seed, ops, replay))
	}
}

func (op migrationOp) next(mask int) (int, int) {
	v := op.version
	next := mask
	const all = 15
	switch op.command {
	case "up":
		next |= v
	case "down":
		next &^= v
	case "to":
		through := 2*v - 1
		if mask > through {
			next &= through
		} else {
			next |= through
		}
	case "forward":
		for i := 0; i < op.count && next != all; i++ {
			next |= next + 1
		}
	case "rollback", "redo":
		for i := 0; i < op.count && next != 0; i++ {
			next &^= 1 << (bits.Len(uint(next)) - 1)
		}
		if op.command == "redo" {
			return all, bits.OnesCount(uint(mask^next)) + bits.OnesCount(uint(all^next))
		}
	case "retry":
		if mask&v != 0 {
			return mask, 2
		}
		next |= v
	case "progress":
		next ^= v
	case "cancel", "abort": // No commit.
	default:
		panic(op.command)
	}
	return next, bits.OnesCount(uint(next ^ mask))
}

func (op migrationOp) apply(ctx context.Context, r migrate.Runner, files, broken fstest.MapFS) error {
	r.Sources = []fs.FS{files}
	v := migrate.Version(op.version)
	switch op.command {
	case "up":
		return r.Up(ctx, v)
	case "down":
		return r.Down(ctx, v)
	case "to":
		return r.To(ctx, v)
	case "forward":
		return r.Forward(ctx, op.count)
	case "rollback":
		return r.Rollback(ctx, op.count)
	case "redo":
		return r.Redo(ctx, op.count)
	case "retry":
		return r.RedoVersion(ctx, v)
	case "cancel":
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if err := r.RedoVersion(canceled, v); !errors.Is(err, context.Canceled) {
			return errors.Join(errors.New("cancellation not reported"), err)
		}
	case "abort":
		r.Sources = []fs.FS{broken}
		if err := r.RedoVersion(ctx, v); err == nil || !strings.Contains(err.Error(), "schedule_guard") {
			return errors.Join(errors.New("expected constraint failure after first write"), err)
		}
	case "progress":
		r.Progress = brokenProgress{err: io.ErrClosedPipe}
		if err := r.RedoVersion(ctx, v); !errors.Is(err, io.ErrClosedPipe) {
			return errors.Join(errors.New("lost post-commit error"), err)
		}
	default:
		panic(op.command)
	}
	return nil
}
