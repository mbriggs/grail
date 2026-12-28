package job

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	pgtest "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

// However a job ends, OnStop can say what is lost.
func TestStopHasValue(t *testing.T) {
	t.Parallel()
	refused := errors.New("refused")
	bothEngines(t, func(t *testing.T, db record.DB) {
		for _, tt := range []struct {
			name    string
			payload string
			handler func(calls int) error
			resolve error
			late    bool
			cause   error
			calls   int
			want    string
		}{
			{name: "failed", payload: "ada", handler: func(int) error { return refused }, cause: refused, calls: 1, want: "ada at home"},
			{name: "panicked", payload: "ada", handler: func(int) error { panic("oops") }, calls: 1, want: "ada at home"},
			{name: "not resolved", payload: "ada", resolve: refused, cause: ErrDeserialization, want: "ada"},
			{name: "too late", payload: "ada", late: true, cause: ErrExpired, want: "ada"},
			{name: "not decoded", payload: "", cause: ErrInvalidPayload, want: "nothing"},
		} {
			for _, transactional := range []bool{false, true} {
				ctx, q := t.Context(), Queue[letter](strings.ReplaceAll(tt.name, " ", "_")+fmt.Sprint(transactional))
				calls, got := 0, []string{}
				r := Runner[letter]{Queue: q, Attempts: 1, OnStop: func(_ context.Context, _ record.Tx, value *letter, stop Stop) error {
					if tt.cause != nil && !errors.Is(stop.Cause, tt.cause) {
						t.Error(tt.name, stop.Cause)
					}
					if value == nil {
						got = append(got, "nothing")
					} else {
						got = append(got, value.To+value.Address)
					}
					return nil
				}, Resolve: func(_ context.Context, _ record.Tx, value *letter) error {
					if tt.resolve == nil {
						value.Address = " at home"
					}
					return tt.resolve
				}}
				handler := r.Handle(func(context.Context, int64, letter) error { calls++; return tt.handler(calls) })
				if transactional {
					handler = r.HandleTx(func(context.Context, record.Tx, int64, letter) error { calls++; return tt.handler(calls) })
				}
				var options Options
				if tt.late {
					options.StartWithin = time.Minute
				}
				if tt.payload == "" {
					check(t, Queue[int](q).Submit(ctx, db, 1))
				} else {
					check(t, q.SubmitWith(ctx, db, letter{To: tt.payload}, options))
				}
				if tt.late {
					makeLate(t, db)
				}
				if worked, _ := pollHandler(t, ctx, db, handler); !worked { //nolint:errcheck // OnStop checks the cause.
					t.Fatal(tt.name, "found no job")
				}
				if calls != tt.calls || len(got) != 1 || got[0] != tt.want {
					t.Errorf("%s, transactional %v: ran %d times and stopped with %q", tt.name, transactional, calls, got)
				}
			}
		}
	})
}

type letter struct {
	To string
	// Address is what Resolve looks up.
	Address string `json:"-"`
}

// fussy counts how often it is decoded, which an application can make slow.
type fussy struct{ Name string }

var fussyDecodes atomic.Int32

func (f *fussy) UnmarshalJSON(data []byte) error {
	fussyDecodes.Add(1)
	if string(data) == `"broken"` {
		return errors.New("broken")
	}
	f.Name = string(data)
	return nil
}

// Decoding happens once, whatever ends the job, and never for a callback that isn't there.
func TestStopDecodesOnce(t *testing.T) { //nolint:paralleltest // Both engines count with fussyDecodes.
	t.Run("postgres", func(t *testing.T) { stopDecodesOnce(t, pg.Wrap(pgtest.Postgres(t, Migrations()))) }) //nolint:paralleltest // As above.
	t.Run("sqlite", func(t *testing.T) { stopDecodesOnce(t, sqlite.Wrap(migratedQueue(t))) })               //nolint:paralleltest // As above.
}

// Without callbacks, all jobs of a queue share one handler on SQLite. Start them without
// the database, whose locks would keep the race detector from seeing two at once.
func TestUnstartedJobsAtOnce(t *testing.T) {
	t.Parallel()
	h, err := Runner[letter]{Queue: "letters"}.sqliteBind(false, func(context.Context, record.Tx, int64, letter) error { return errors.New("ran") })
	check(t, err)
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			// The canceled context ends each one when it wants to save.
			ctx, cancel := context.WithCancel(context.Background()) //nolint:usetesting // Canceled below.
			cancel()
			if err := h.Run(ctx, closedDB(t), sqliteLease{Queue: "letters", Attempt: 1, Payload: []byte(`{}`), late: true}, time.Now()); err == nil {
				t.Error("saved without a database")
			}
		})
	}
	group.Wait()
}

func closedDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	check(t, err)
	check(t, db.Close())
	return db
}

func stopDecodesOnce(t *testing.T, db record.DB) {
	t.Helper()
	ctx := t.Context()
	for i, tt := range []struct {
		payload     string
		late, quiet bool
		want        int32
	}{{"broken", false, false, 1}, {"ada", true, false, 1}, {"broken", true, false, 1}, {"ada", true, true, 0}} {
		q := Queue[fussy](fmt.Sprintf("fussy%d", i))
		stops := 0
		r := Runner[fussy]{Queue: q, Attempts: 1}
		if !tt.quiet {
			r.OnStop = func(_ context.Context, _ record.Tx, value *fussy, _ Stop) error {
				if stops++; (value == nil) != (tt.payload == "broken") {
					t.Error(tt.payload, value)
				}
				return nil
			}
		}
		var options Options
		if tt.late {
			options.StartWithin = time.Minute
		}
		check(t, Queue[string](q).SubmitWith(ctx, db, tt.payload, options))
		if tt.late {
			makeLate(t, db)
		}
		fussyDecodes.Store(0)
		worked, _ := pollHandler(t, ctx, db, r.Handle(func(context.Context, int64, fussy) error { t.Error("ran"); return nil })) //nolint:errcheck // Only the decoding matters.
		if n := fussyDecodes.Load(); !worked || n != tt.want || stops != 1 && !tt.quiet {
			t.Errorf("%+v: decoded %d times, stopped %d times", tt, n, stops)
		}
	}
}

// Nobody asks a rule about a job whose worker died in its last attempt, so only OnStop
// hears of it.
func TestStopAfterCrash(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[letter] = "letters"
		var stopped []string
		r := Runner[letter]{Queue: q, Attempts: 1, Rules: []Rule[letter]{{Name: "any", Attempts: 1, Match: func(error) bool { return true },
			Handle: func(context.Context, record.Tx, *letter, Stop) error { t.Error("asked the rule"); return nil }}},
			OnStop: func(_ context.Context, _ record.Tx, value *letter, _ Stop) error {
				stopped = append(stopped, value.To)
				return nil
			}}
		never := errors.New("ran again")
		for _, handler := range []Handler{r.Handle(func(context.Context, int64, letter) error { return never }),
			r.HandleTx(func(context.Context, record.Tx, int64, letter) error { return never })} {
			stopped = nil
			check(t, q.Submit(ctx, db, letter{To: "ada"}))
			loseClaim(t, db)
			worked, err := pollHandler(t, ctx, db, handler)
			if !worked || err == nil || errors.Is(err, never) || len(stopped) != 1 || stopped[0] != "ada" {
				t.Error(worked, err, stopped)
			}
		}
	})
}

// loseClaim makes every job look like one whose only attempt died with its worker.
func loseClaim(t *testing.T, db record.DB) {
	t.Helper()
	table := "grail_jobs.pending"
	if db.Dialect() == arel.SQLite {
		table = "grail_jobs_pending"
	}
	if n, err := db.Exec(t.Context(), "UPDATE "+table+" SET attempts=1"); err != nil || n == 0 {
		t.Fatal(n, err)
	}
}
