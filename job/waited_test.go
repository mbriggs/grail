package job

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func backdate(t *testing.T, ctx context.Context, db record.DB, id int64, column string, ago time.Duration) {
	t.Helper()
	table := database(db, "grail_jobs.pending", "grail_jobs_pending")
	at := database(db, "clock_timestamp()-$2*interval '1 millisecond'", sqliteNow+"-$2")
	n, err := db.Exec(ctx, "UPDATE "+table+" SET "+column+"="+at+" WHERE id=$1", id, ago.Milliseconds())
	if check(t, err); n != 1 {
		t.Fatal("changed", n)
	}
}

// turns plays with jobs that share a key. Nobody starts them unless a test says so.
type turns struct {
	*testing.T
	db record.DB
}

const turned Queue[string] = "turned"

func (s turns) submit(q Queue[string], opts Options, due time.Duration) int64 {
	s.Helper()
	opts.Concurrency.Key, opts.Concurrency.Group = "one", "shared"
	id := submitted(s.T, s.db, q, opts)
	s.ago(id, "available_at", due)
	return id
}

func (s turns) ago(id int64, column string, ago time.Duration) {
	s.Helper()
	backdate(s.T, s.Context(), s.db, id, column, ago)
}

// claim gives a job to a worker whose claim ends then.
func (s turns) claim(id int64, ago time.Duration) {
	s.Helper()
	_, err := s.db.Exec(s.Context(), "UPDATE "+tableOf(s.db, "pending")+" SET "+database(s.db, "claim_token", "token")+"='a',attempts=1 WHERE id=$1", id)
	check(s.T, err)
	s.ago(id, "available_at", ago)
}

func (s turns) finish(id int64) {
	s.Helper()
	_, err := s.db.Exec(s.Context(), "DELETE FROM "+tableOf(s.db, "pending")+" WHERE id=$1", id)
	check(s.T, err)
}

// expire ends a reservation, and lets the next job have the turn.
func (s turns) expire(ids ...int64) {
	s.Helper()
	for _, id := range ids {
		s.ago(id, "reserved_until", time.Minute)
	}
	_, err := (Dispatcher{BatchSize: 5}).SweepBlocked(s.Context(), s.db)
	check(s.T, err)
}

func (s turns) want(q Queue[string], latency time.Duration, states map[int64]State) {
	s.Helper()
	stats, err := q.Stats(s.Context(), s.db)
	check(s.T, err)
	if stats.Latency < latency-time.Second || stats.Latency > latency+5*time.Minute {
		s.Errorf("waits %v, want %v", stats.Latency, latency)
	}
	all, err := jobadmin.Stats(s.Context(), s.db)
	check(s.T, err)
	for _, one := range all {
		if one.Queue == string(q) && (one.Latency-stats.Latency).Abs() > time.Minute {
			s.Errorf("waits %v among all queues, and %v alone", one.Latency, stats.Latency)
		}
	}
	for id, state := range states {
		found, err := Find(s.Context(), s.db, id)
		check(s.T, err)
		if len(found) != 1 || found[0].State != state {
			s.Errorf("job %d is %+v, want %s", id, found, state)
		}
	}
}

func (s turns) due(id int64, ago time.Duration) {
	s.Helper()
	found, err := Find(s.Context(), s.db, id)
	check(s.T, err)
	if got := time.Since(found[0].DueAt); got < ago-time.Second || got > ago+5*time.Minute {
		s.Errorf("job %d was due %v ago, want %v", id, got, ago)
	}
}

// Latency tells how long work needs a worker, whoever has the turn.
func TestWaitingTimeOfTurns(t *testing.T) {
	t.Parallel()
	const hour = time.Hour
	for name, play := range map[string]func(turns){
		"a new job takes the turn": func(s turns) {
			first := s.submit(turned, Options{}, 3*hour)
			s.ago(first, "reserved_until", time.Minute)
			second := s.submit(turned, Options{Concurrency: Concurrency{OnConflict: Discard}}, 0)
			s.want(turned, 3*hour, map[int64]State{first: StateBlocked, second: StateReady})
			s.ago(second, "available_at", hour)
			s.expire(second)
			s.want(turned, 3*hour, map[int64]State{first: StateReady, second: StateBlocked})
			s.due(first, 3*hour)
			s.due(second, hour)
		},
		"a waiting job takes the turn": func(s turns) {
			first := s.submit(turned, Options{}, 3*hour)
			second := s.submit(turned, Options{}, 2*hour)
			s.want(turned, 3*hour, nil)
			s.expire(first)
			s.want(turned, 3*hour, map[int64]State{first: StateBlocked, second: StateReady})
			s.due(second, 0) // It couldn't start before.
		},
		"another queue takes the turn": func(s turns) {
			first := s.submit(turned, Options{}, 3*hour)
			second := s.submit("other", Options{}, 2*hour)
			s.expire(first)
			s.want(turned, 3*hour, map[int64]State{first: StateBlocked, second: StateReady})
			s.want("other", 0, nil)
		},
		"a lower limit takes several turns": func(s turns) {
			two := Options{Concurrency: Concurrency{Limit: 2}}
			first, second := s.submit(turned, two, 3*hour), s.submit(turned, two, 2*hour)
			s.ago(first, "reserved_until", time.Minute)
			s.ago(second, "reserved_until", time.Minute)
			third := s.submit(turned, Options{Priority: -1}, 0)
			s.expire()
			s.expire()
			s.want(turned, 3*hour, map[int64]State{first: StateBlocked, second: StateBlocked, third: StateReady})
		},
		"a dead worker": func(s turns) {
			first := s.submit(turned, Options{}, 5*hour)
			s.claim(first, 3*hour)
			s.want(turned, 3*hour, map[int64]State{first: StateExpired})
			second := s.submit(turned, Options{}, 0)
			s.want(turned, 3*hour, map[int64]State{first: StateBlocked, second: StateReady})
		},
		"the next job runs": func(s turns) {
			first := s.submit(turned, Options{}, 3*hour)
			second := s.submit(turned, Options{}, 2*hour)
			s.expire(first)
			s.claim(second, -hour)
			s.want(turned, 0, map[int64]State{first: StateBlocked, second: StateClaimed})
			s.finish(second)
			s.want(turned, 0, map[int64]State{first: StateReady})
			s.due(first, 0)
		},
		"work goes on past a lost turn": func(s turns) {
			first := s.submit(turned, Options{}, 3*hour)
			second, third := s.submit(turned, Options{Priority: -2}, 2*hour), s.submit(turned, Options{Priority: -1}, 2*hour)
			s.expire(first)
			s.claim(second, -hour)
			s.finish(second)
			s.want(turned, 0, map[int64]State{first: StateBlocked, third: StateReady})
		},
		"the next worker dies": func(s turns) {
			first := s.submit(turned, Options{}, 3*hour)
			second := s.submit(turned, Options{}, 2*hour)
			s.expire(first)
			s.claim(second, hour)
			s.want(turned, hour, map[int64]State{first: StateBlocked, second: StateExpired})
			s.expire()
			s.want(turned, hour, map[int64]State{first: StateReady, second: StateBlocked})
			s.due(first, 0)
		},
		"a higher limit": func(s turns) {
			first := s.submit(turned, Options{}, 3*hour)
			second := s.submit(turned, Options{}, 2*hour)
			s.expire(first)
			third := s.submit(turned, Options{Priority: 1, Concurrency: Concurrency{Limit: 2}}, 0)
			s.want(turned, 3*hour, map[int64]State{first: StateReady, second: StateReady, third: StateBlocked})
			s.due(first, 3*hour)
		},
		"the ready job is deleted": func(s turns) {
			first := s.submit(turned, Options{}, 3*hour)
			second := s.submit(turned, Options{}, 2*hour)
			s.expire(first)
			s.finish(second)
			s.want(turned, 3*hour, map[int64]State{first: StateReady})
			s.due(first, 3*hour)
		},
		"another key is taken": func(s turns) {
			first := s.submit(turned, Options{}, 3*hour)
			s.submit(turned, Options{}, 2*hour)
			s.expire(first)
			s.claim(submitted(s.T, s.db, turned, Options{Concurrency: Concurrency{Key: "two"}}), -hour)
			s.want(turned, 3*hour, map[int64]State{first: StateBlocked})
		},
		"a job that ran since": func(s turns) {
			first := s.submit(turned, Options{}, 3*hour)
			second := s.submit(turned, Options{}, 2*hour)
			s.expire(first)
			s.expire(second)
			s.want(turned, 3*hour, map[int64]State{first: StateReady, second: StateBlocked})
			s.finish(second) // Nobody else is there to end what waited before.
			broken := errors.New("broken")
			if _, err := pollHandler(s.T, s.Context(), s.db, turned.Handle(func(context.Context, int64, string) error { return broken })); !errors.Is(err, broken) {
				s.Error(err)
			}
			third := s.submit(turned, Options{}, 0)
			s.want(turned, 0, map[int64]State{first: StateScheduled, third: StateReady})
			s.ago(first, "available_at", hour)
			_, err := (Dispatcher{BatchSize: 5}).DispatchNext(s.Context(), s.db)
			check(s.T, err)
			s.want(turned, 0, map[int64]State{first: StateBlocked, third: StateReady})
		},
		"a job without a turn": func(s turns) {
			first := s.submit(turned, Options{}, 0)
			second := s.submit(turned, Options{}, 3*hour)
			s.want(turned, 0, map[int64]State{first: StateReady, second: StateBlocked})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bothEngines(t, func(t *testing.T, db record.DB) { play(turns{t, db}) })
		})
	}
}

func TestStartedAt(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[string] = "work"
		id := submitted(t, db, q, Options{})
		started := func() time.Time {
			t.Helper()
			found, err := Find(ctx, db, id)
			check(t, err)
			return found[0].StartedAt
		}
		table, token := database(db, "grail_jobs.pending", "grail_jobs_pending"), database(db, "claim_token", "token")
		set := func(change string) {
			t.Helper()
			_, err := db.Exec(ctx, "UPDATE "+table+" SET "+change)
			check(t, err)
		}
		broken := errors.New("broken")
		handler := q.Handle(func(ctx context.Context, _ int64, _ string) error {
			first := started()
			if age := time.Since(first); age < -time.Minute || age > time.Minute {
				t.Errorf("started at %v", first)
			}
			// A renewal moves the end of the claim, and may name the token again.
			backdate(t, ctx, db, id, "started_at", 13*time.Hour)
			old := started()
			set("available_at=" + database(db, "clock_timestamp()+interval '1 minute'", sqliteNow+"+60000"))
			set(token + "=" + token)
			if !started().Equal(old) || time.Since(old) < 12*time.Hour {
				t.Errorf("renewed: %v became %v", old, started())
			}
			before := func(at time.Time) int {
				found, err := List(ctx, db, Filter{StartedBefore: at}, Located{}, 9)
				check(t, err)
				return len(found)
			}
			if before(time.Now().Add(-12*time.Hour)) != 1 || before(old) != 0 || before(old.Add(500*time.Microsecond)) != 1 {
				t.Error("the list doesn't follow StartedBefore")
			}
			return broken
		})
		if _, err := pollHandler(t, ctx, db, handler); !errors.Is(err, broken) {
			t.Fatal(err)
		}
		if at := started(); !at.IsZero() {
			t.Errorf("waits for its next attempt, but started at %v", at)
		}
		if found, err := List(ctx, db, Filter{StartedBefore: time.Now().Add(time.Hour)}, Located{}, 9); err != nil || len(found) != 0 {
			t.Errorf("nobody has the job, but the list has %v, %v", found, err)
		}
		dueNow(t, db)
		_, err := pollHandler(t, ctx, db, q.Handle(func(ctx context.Context, _ int64, _ string) error {
			if time.Since(started()) > time.Minute {
				t.Error("the second attempt has the time of the first")
			}
			// Another worker takes it over after this one died.
			backdate(t, ctx, db, id, "started_at", 13*time.Hour)
			set(token + "='b'")
			if time.Since(started()) > time.Minute {
				t.Error("taken over with the time of the last worker")
			}
			return nil
		}))
		if err == nil {
			t.Error("finished a job that it lost")
		}
	})
}

// Clearing what waited before must not keep other workers off those jobs while this one works.
func TestLostTurnStaysFree(t *testing.T) {
	t.Parallel()
	pool := testdb.Postgres(t, Migrations())
	s := turns{t, pg.Wrap(pool)}
	first := s.submit(turned, Options{}, 3*time.Hour)
	second := s.submit(turned, Options{}, 2*time.Hour)
	s.expire(first)
	ran := false
	_, err := pollHandler(t, t.Context(), s.db, turned.HandleTx(func(ctx context.Context, _ record.Tx, id int64, _ string) error {
		ran = id == second
		_, lockErr := pool.Exec(ctx, "SELECT FROM grail_jobs.pending WHERE id=$1 FOR UPDATE NOWAIT", first)
		return lockErr
	}))
	if check(t, err); !ran {
		t.Fatal("another job ran")
	}
	// It got the turn when the work was done, and the next claim finds nothing left to clear.
	s.want(turned, 3*time.Hour, map[int64]State{first: StateReady})
	s.claim(first, -time.Hour)
	s.want(turned, 0, map[int64]State{first: StateClaimed})
}
