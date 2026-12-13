package job

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"grail/internal/testdb"
)

type renewFunc func(context.Context) (pgconn.CommandTag, error)

func (f renewFunc) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return f(ctx)
}

var outage = errors.New("connection unavailable")

func TestHeartbeatHistories(t *testing.T) {
	// All success/transient-failure prefixes of length four end in
	// definitive ownership loss. Only confirmed writes extend the lease.
	for mask := 0; mask < 16; mask++ {
		t.Run(fmt.Sprintf("%04b", mask), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				deadline := time.Now().Add(lease)
				n := 0
				db := renewFunc(func(ctx context.Context) (pgconn.CommandTag, error) {
					if d, ok := ctx.Deadline(); !ok || d.After(deadline) || !time.Now().Before(deadline) {
						t.Fatal("attempt outside lease", d, deadline)
					}
					n++
					if n == 5 {
						return pgconn.NewCommandTag("UPDATE 0"), nil
					}
					if mask&(1<<(n-1)) != 0 {
						return pgconn.CommandTag{}, outage
					}
					deadline = time.Now().Add(lease)
					return pgconn.NewCommandTag("UPDATE 1"), nil
				})
				err := (claim{polled: time.Now()}).heartbeat(t.Context(), db)
				if n != 5 || !errors.Is(err, ErrClaimLost) {
					t.Fatalf("calls=%d err=%v", n, err)
				}
			})
		})
	}
}

func TestHeartbeatOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		db := renewFunc(func(ctx context.Context) (pgconn.CommandTag, error) {
			calls++
			if calls > 60 {
				t.Fatal("unbounded retries")
			}
			if calls > 1 {
				<-ctx.Done()
			}
			return pgconn.CommandTag{}, outage
		})
		err := (claim{polled: time.Now()}).heartbeat(t.Context(), db)
		if time.Since(start) != lease || !errors.Is(err, ErrClaimLost) || !errors.Is(err, outage) {
			t.Fatal(time.Since(start), err)
		}
	})
}

func TestGraceReleasesClaim(t *testing.T) {
	db := testdb.Postgres(t, Migrations())
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	const q Queue[int] = "cleanup"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, 1) }))
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	w := Worker{Grace: time.Millisecond, OnError: func(err error) { t.Error(err) }, Queues: []Poll{func(work context.Context) (bool, error) {
		return q.PerformOne(work, db, func(handler context.Context, _ int64, _ int) error {
			cancel()
			<-handler.Done()
			return fmt.Errorf("stopping: %w", handler.Err())
		})
	}}}
	check(t, w.Run(run))
	next, err := take(ctx, db, string(q), 0)
	check(t, err)
	if next.attempt != 1 {
		t.Fatalf("interruption cost an attempt: %d", next.attempt)
	}
}

func TestHeartbeatDuringUnwind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		beats := 0
		db := renewFunc(func(ctx context.Context) (pgconn.CommandTag, error) {
			if ctx.Err() != nil {
				t.Error("renewal inherited cancellation")
			}
			beats++
			return pgconn.NewCommandTag("UPDATE 1"), nil
		})
		err := (claim{polled: time.Now()}).guard(ctx, db, func(work context.Context) {
			cancel()
			<-work.Done()
			time.Sleep(lease + time.Second)
		})
		check(t, err)
		if beats != 3 {
			t.Fatalf("renewed %d times during unwind", beats)
		}
	})
}

func TestHeartbeatDelayedStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := claim{polled: time.Now()}
		time.Sleep(lease)
		db := renewFunc(func(ctx context.Context) (pgconn.CommandTag, error) { return pgconn.NewCommandTag("UPDATE 0"), nil })
		err := c.guard(t.Context(), db, func(context.Context) { t.Error("started after lease expiry") })
		if !errors.Is(err, ErrClaimLost) {
			t.Fatal(err)
		}
	})
}

func TestGraceClassification(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errGraceExpired)
	for _, err := range []error{nil, errors.New("write failed"), errors.Join(context.Canceled, outage), context.DeadlineExceeded} {
		if graceInterrupted(ctx, err) {
			t.Fatal("lost application outcome", err)
		}
	}
	if graceInterrupted(t.Context(), context.Canceled) {
		t.Fatal("application cancellation classified as shutdown")
	}
}
