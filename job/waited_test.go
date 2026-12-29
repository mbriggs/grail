package job

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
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

// Jobs that take turns lose the turn if nobody starts them. How long the queue has waited
// must not begin again each time.
func TestWaitingTimeOfTurns(t *testing.T) {
	t.Parallel()
	const mail, other Queue[string] = "mail", "other"
	key := Concurrency{Key: "one", Group: "shared"}
	turn := Options{Concurrency: key}
	for _, tt := range []struct {
		name  string
		next  Queue[string]
		due   time.Duration // How long ago the waiting job was due.
		claim bool          // A worker took the first job and died.
		want  time.Duration
	}{
		{name: "due before", next: mail, due: 5 * time.Hour, want: 3 * time.Hour},
		{name: "due later", next: mail, due: time.Hour, want: time.Hour},
		{name: "another queue", next: other, due: 5 * time.Hour},
		{name: "a job that ran", next: mail, due: 5 * time.Hour, claim: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			bothEngines(t, func(t *testing.T, db record.DB) {
				ctx := t.Context()
				first := submitted(t, db, mail, turn)
				backdate(t, ctx, db, first, "available_at", 3*time.Hour)
				next := submitted(t, db, tt.next, turn)
				backdate(t, ctx, db, next, "available_at", tt.due)
				if tt.claim {
					_, err := db.Exec(ctx, database(db, "UPDATE grail_jobs.pending SET claim_token='a',attempts=1", "UPDATE grail_jobs_pending SET token='a',attempts=1")+" WHERE id=$1", first)
					check(t, err)
				}
				check(t, mail.Pause(ctx, db))
				backdate(t, ctx, db, first, "reserved_until", time.Minute)
				if n, err := (Dispatcher{BatchSize: 5}).SweepBlocked(ctx, db); n != 1 || err != nil {
					t.Fatal(n, err)
				}
				found, err := Find(ctx, db, first, next)
				check(t, err)
				if found[0].State != StateBlocked || found[1].State != StateReady {
					t.Fatalf("the turn didn't pass: %+v", found)
				}
				stats, err := tt.next.Stats(ctx, db)
				check(t, err)
				if stats.Latency < tt.want || stats.Latency > tt.want+30*time.Minute {
					t.Fatalf("waited %v, want %v", stats.Latency, tt.want)
				}
			})
		})
	}
}

// Waiting for a turn behind work that ran says nothing about the workers.
func TestWaitingTimeAfterFinish(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[string] = "mail"
		turn := Options{Concurrency: Concurrency{Key: "one"}}
		first := submitted(t, db, q, turn)
		next := submitted(t, db, q, turn)
		backdate(t, ctx, db, first, "available_at", 3*time.Hour)
		backdate(t, ctx, db, next, "available_at", 3*time.Hour)
		worked, err := pollHandler(t, ctx, db, q.Handle(func(context.Context, int64, string) error { return nil }))
		if check(t, err); !worked {
			t.Fatal("no job")
		}
		stats, err := q.Stats(ctx, db)
		check(t, err)
		if stats.Ready != 1 || stats.Latency > 30*time.Minute {
			t.Fatalf("a job that had to wait its turn counts as %+v", stats)
		}
	})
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
