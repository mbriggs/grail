package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

var (
	ErrSchedule = errors.New("sqlitejob: invalid schedule")
	errExpired  = errors.New("sqlitejob: final attempt expired")
)

// Runner performs external work. The handler must tolerate redelivery.
// Busy database errors return to the caller for the next poll. Finalization
// failures leave the lease for expiry rather than repeating the handler here.
type Runner struct {
	Queue    string
	Attempts int
	Wait     time.Duration
}

type Handler struct {
	Queue string
	Run   func(context.Context, *sql.DB, Claim, time.Time) error
}

func (r Runner) Handle(fn func(context.Context, int64, []byte) error) Handler {
	if fn == nil {
		return Handler{}
	}
	return r.bind(func(ctx context.Context, db *sql.DB, r Runner, c Claim, polled time.Time) error {
		return r.execute(ctx, db, c, polled, fn)
	})
}

func (r Runner) bind(run func(context.Context, *sql.DB, Runner, Claim, time.Time) error) Handler {
	if r.Queue == "" || r.Attempts < 0 || r.Wait < 0 {
		return Handler{}
	}
	if r.Attempts == 0 {
		r.Attempts = 5
	}
	if r.Wait == 0 {
		r.Wait = 3 * time.Second
	}
	return Handler{Queue: r.Queue, Run: func(ctx context.Context, db *sql.DB, c Claim, polled time.Time) error {
		return run(ctx, db, r, c, polled)
	}}
}

func (h Handler) PerformOne(ctx context.Context, db *sql.DB) (bool, error) {
	if db == nil || h.Run == nil {
		return false, ErrSchedule
	}
	polled := time.Now()
	c, err := Take(ctx, db, h.Queue)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, h.Run(ctx, db, c, polled)
}

func (r Runner) execute(ctx context.Context, db *sql.DB, c Claim, polled time.Time, handle func(context.Context, int64, []byte) error) error {
	ctx = jobrun.AttemptContext(ctx, r.Queue, c.ID, c.Attempt, "")
	var failure error
	err := jobrun.Guard(ctx, polled, func(tick context.Context) error { return c.Renew(tick, db) }, func(work context.Context) {
		failure = r.invoke(c, func() error { return handle(work, c.ID, c.Payload) })
	})
	if err != nil {
		return jobrun.Finish(context.WithoutCancel(ctx), failure, err, false)
	}
	return r.resolve(ctx, db, c, failure)
}

func (r Runner) invoke(c Claim, handle func() error) (failure error) {
	if c.Attempt > r.Attempts {
		return errExpired
	}
	defer func() {
		if v := recover(); v != nil {
			failure = fmt.Errorf("sqlitejob: handler panic: %v", v)
		}
	}()
	return handle()
}

func (r Runner) resolve(ctx context.Context, db *sql.DB, c Claim, failure error) error {
	var err error
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	park := c.Attempt >= r.Attempts || errors.Is(failure, jobrun.ErrInvalidPayload)
	switch {
	case failure == nil:
		err = c.Finish(finish, db)
	case jobrun.Interrupted(ctx, failure):
		failure = nil
		err = c.Release(finish, db)
	case park:
		err = c.apply(finish, db, "UPDATE grail_jobs_pending SET token=NULL, reserved_until=NULL, failures=failures+1, failed_at="+now+", last_error=?", diagnostic(failure))
	default:
		delay := r.Wait.Milliseconds()
		if r.Wait%time.Millisecond != 0 {
			delay++
		}
		err = c.apply(finish, db, "UPDATE grail_jobs_pending SET token=NULL, reserved_until=NULL, admission=CASE WHEN key_digest IS NULL THEN 'ready' ELSE 'scheduled' END, available_at="+now+"+?, last_error=?", delay, diagnostic(failure))
	}
	return jobrun.Finish(finish, failure, err, park)
}

// Match the PostgreSQL character budget without binding unbounded strings
// to SQLite. Keep the original error for errors.Is, reporting and the caller.
func diagnostic(err error) string {
	var out strings.Builder
	left := 8192
	for _, r := range err.Error() {
		if r == 0 {
			r = '�'
		}
		out.WriteRune(r)
		left--
		if left == 0 {
			break
		}
	}
	return out.String()
}
