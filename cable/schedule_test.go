package cable_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
)

type logOp struct{ actor, topic, command int }

func TestCursorSchedule(t *testing.T) {
	seeds, err := sim.Seeds()
	check(t, err)
	run := func(t *testing.T, store logStore) {
		trial := 0
		for _, seed := range seeds {
			ops := sim.Schedule(seed, 50, func(r *rand.Rand) logOp {
				return logOp{r.IntN(2), r.IntN(2), r.IntN(6)}
			})
			replay := func(trace []logOp) (string, error) {
				trial++
				return replayLog(t.Context(), store, trial, trace)
			}
			invariant, err := replay(ops)
			if err != nil {
				trace := sim.Shrink(ops, func(trace []logOp) bool {
					failure, _ := replay(trace)
					return failure == invariant
				})
				t.Fatalf("GRAIL_SIM_SEED=%d %s: %v, reduced trace %+v", seed, invariant, err, trace)
			}
		}
	}
	t.Run("Postgres", func(t *testing.T) {
		run(t, cable.Postgres{DB: testdb.Postgres(t, cable.Migrations())})
	})
	t.Run("SQLite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "log.db")
		r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}
		check(t, r.Migrate(t.Context()))
		db, err := sql.Open("sqlite", path)
		check(t, err)
		defer func() {
			if closeErr := db.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		}()
		run(t, cable.SQLite{DB: db})
	})
}

// A trim discards history, never the topic's position. Each reader must
// detect a gap before resuming at the current head after a disconnect.
func replayLog(ctx context.Context, store logStore, trial int, ops []logOp) (string, error) {
	topics := [2]string{fmt.Sprintf("a-%d", trial), fmt.Sprintf("b-%d", trial)}
	var history [2][]string
	var removed [2]int
	var cursors [2][2]int
	for step, op := range ops {
		i := op.topic
		body := fmt.Sprintf("%d/%d", op.actor, step)
		switch op.command {
		case 0:
			if _, err := store.Trim(ctx, time.Now().Add(time.Hour), 10000); err != nil {
				return "trim", err
			}
			for j := range topics {
				removed[j] = len(history[j])
			}
		case 1:
			cursors[op.actor][i] = len(history[i])
		case 2:
			batch := []cable.Broadcast{{Topic: topics[i], Payload: []byte(body)}, {Topic: topics[1-i], Payload: []byte(body)}}
			if err := store.BroadcastBatch(ctx, batch); err != nil {
				return "batch", err
			}
			for j := range topics {
				history[j] = append(history[j], body)
			}
		default:
			pos, err := store.Broadcast(ctx, topics[i], []byte(body))
			if err != nil {
				return "broadcast", err
			}
			history[i] = append(history[i], body)
			if pos != int64(len(history[i])) {
				return "position", fmt.Errorf("step %d got %d want %d", step, pos, len(history[i]))
			}
		}
		for j, topic := range topics {
			head, err := store.Head(ctx, topic)
			if err != nil {
				return "head", err
			}
			if head != int64(len(history[j])) {
				return "head position", fmt.Errorf("step %d topic %s got %d want %d", step, topic, head, len(history[j]))
			}
			cursor := &cursors[op.actor][j]
			rows, err := store.Read(ctx, topic, int64(*cursor), 2)
			if *cursor < removed[j] {
				if !errors.Is(err, cable.ErrGap) {
					return "gap", fmt.Errorf("step %d topic %s cursor %d trimmed %d got %w", step, topic, *cursor, removed[j], err)
				}
				*cursor = len(history[j])
				continue
			}
			if err != nil {
				return "read", err
			}
			if len(rows) != min(2, len(history[j])-*cursor) {
				return "page", fmt.Errorf("step %d topic %s cursor %d head %d returned %d", step, topic, *cursor, head, len(rows))
			}
			for _, row := range rows {
				if row.Position != int64(*cursor+1) || string(row.Payload) != history[j][*cursor] {
					return "order", fmt.Errorf("step %d topic %s cursor %d got %+v", step, topic, *cursor, row)
				}
				*cursor++
			}
		}
	}
	return "", nil
}
