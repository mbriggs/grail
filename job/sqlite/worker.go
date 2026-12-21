package sqlitejob

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/record/sqlite"
)

var (
	errSchedule = errors.New("sqlitejob: invalid schedule")
	errExpired  = errors.New("sqlitejob: final attempt expired")
)

// claimRunner performs external work. The handler must tolerate redelivery.
// Busy database errors return to the caller for the next poll. Finalization
// failures leave the lease for expiry rather than repeating the handler here.
type claimRunner struct {
	Resume   *jobrun.Resume
	Decide   func(map[string]int, error) (jobrun.Decision, bool)
	Stop     func(context.Context, *sqlite.Tx, lease, jobrun.Decision) error
	Queue    string
	Attempts int
	Wait     time.Duration
}

type claimHandler struct {
	Promote func(promotion)
	Run     func(context.Context, *sql.DB, lease, time.Time) error
	Queue   string
}

func (r claimRunner) handle(fn func(context.Context, int64, []byte) error) claimHandler {
	if fn == nil {
		return claimHandler{}
	}
	return r.bind(func(ctx context.Context, db *sql.DB, r claimRunner, c lease, polled time.Time) error {
		return r.execute(ctx, db, c, polled, fn)
	})
}

func (r claimRunner) bind(run func(context.Context, *sql.DB, claimRunner, lease, time.Time) error) claimHandler {
	if r.Queue == "" || r.Attempts < 0 || r.Wait < 0 {
		return claimHandler{}
	}
	if r.Attempts == 0 {
		r.Attempts = jobrun.DefaultAttempts
	}
	if r.Wait == 0 {
		r.Wait = 3 * time.Second
	}
	return claimHandler{Queue: r.Queue, Run: func(ctx context.Context, db *sql.DB, c lease, polled time.Time) error {
		return run(ctx, db, r, c, polled)
	}}
}

func (h claimHandler) poll(ctx context.Context, db *sql.DB) (bool, error) {
	if db == nil || h.Run == nil {
		return false, errSchedule
	}
	polled := time.Now()
	c, err := single(h.Queue).take(ctx, db, h.Promote)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, h.Run(ctx, db, c, polled)
}

func (r claimRunner) execute(ctx context.Context, db *sql.DB, c lease, polled time.Time, handle func(context.Context, int64, []byte) error) error {
	var failure error
	var resume jobrun.Decision
	err := jobrun.Guard(ctx, polled, func(tick context.Context) error { return c.renew(tick, db) }, func(work context.Context) {
		resume, failure = r.invoke(work, c, false, func(inner context.Context) error { return handle(inner, c.ID, c.Payload) })
	})
	if err != nil {
		return c.finish(context.WithoutCancel(ctx), jobrun.Decision{Cause: failure}, err, false)
	}
	if resume.Progress != nil {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if jobrun.Interrupted(ctx, failure) {
			return c.finish(finish, jobrun.Decision{}, c.releaseWithProgress(finish, db, resume.Progress), true)
		}
		return c.finish(finish, resume, c.applyDecision(finish, db, resume), false)
	}
	return r.resolve(ctx, db, c, failure)
}

func (r claimRunner) invoke(ctx context.Context, c lease, tx bool, handle func(context.Context) error) (resume jobrun.Decision, failure error) {
	if jobrun.DefaultAttempt(c.Attempt, c.counts) > r.Attempts {
		return resume, errExpired
	}
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			failure = fmt.Errorf("sqlitejob: handler panic: %v\n%s", v, debug.Stack())
		}
	}()
	if c.EnvironmentErr != nil {
		return resume, c.EnvironmentErr
	}
	if r.Resume == nil {
		if len(c.Progress) > 0 {
			return resume, fmt.Errorf("%w: saved progress requires a resume policy", jobrun.ErrInvalidStep)
		}
		return resume, handle(ctx)
	}
	data := c.Progress
	if len(data) == 0 {
		data = []byte("{}")
	}
	steps, err := jobrun.LoadSteps(data)
	if err != nil {
		return resume, err
	}
	steps.Transactional = tx
	steps.ResumePending = steps.Current != "" || len(steps.Completed) > 0
	err = func() error {
		defer func() { steps.Closed = true }()
		return handle(context.WithValue(ctx, jobrun.StepsKey{}, steps))
	}()
	if jobrun.Interrupted(ctx, err) {
		if !tx && steps.Advanced {
			raw, encodeErr := json.Marshal(steps.Progress, wirejson.Stored())
			if encodeErr != nil {
				return resume, encodeErr
			}
			resume.Progress = raw
		}
		return resume, err
	}
	return r.Resume.Resolve(steps, c.resumptions(), err)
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
