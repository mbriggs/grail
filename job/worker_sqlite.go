package job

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
	"github.com/mbriggs/grail/report"
)

var (
	errSQLiteSchedule = errors.New("job: invalid schedule")
	errSQLiteExpired  = errors.New("job: final attempt expired")
)

// claimRunner performs external work. The handler must tolerate redelivery.
// Busy database errors return to the caller for the next poll. Finalization
// failures leave the lease for expiry rather than repeating the handler here.
type sqliteClaimRunner struct {
	Resume *jobrun.Resume
	Decide func(map[string]int, error) (jobrun.Decision, bool)
	// Stop reports whether the callback has dealt with the job, so that it can go.
	Stop func(context.Context, *sqlite.Tx, sqliteLease, jobrun.Decision) (bool, error)
	// Unstarted gets the payload of a job whose handler wasn't called.
	Unstarted func([]byte)
	Queue     string
	Attempts  int
	Wait      time.Duration
}

type sqliteClaimHandler struct {
	Promote func(sqlitePromotion)
	Run     func(context.Context, *sql.DB, sqliteLease, time.Time) error
	Queue   string
}

func (r sqliteClaimRunner) handle(fn func(context.Context, int64, []byte) error) sqliteClaimHandler {
	if fn == nil {
		return sqliteClaimHandler{}
	}
	return r.bind(func(ctx context.Context, db *sql.DB, r sqliteClaimRunner, c sqliteLease, _ time.Time) error {
		return r.execute(ctx, db, c, c.granted, fn)
	})
}

func (r sqliteClaimRunner) bind(run func(context.Context, *sql.DB, sqliteClaimRunner, sqliteLease, time.Time) error) sqliteClaimHandler {
	if r.Queue == "" || r.Attempts < 0 || r.Wait < 0 {
		return sqliteClaimHandler{}
	}
	if r.Attempts == 0 {
		r.Attempts = jobrun.DefaultAttempts
	}
	if r.Wait == 0 {
		r.Wait = 3 * time.Second
	}
	return sqliteClaimHandler{Queue: r.Queue, Run: func(ctx context.Context, db *sql.DB, c sqliteLease, polled time.Time) error {
		return run(ctx, db, r, c, polled)
	}}
}

func (h sqliteClaimHandler) poll(ctx context.Context, db *sql.DB) (bool, error) {
	if db == nil || h.Run == nil {
		return false, errSQLiteSchedule
	}
	polled := time.Now()
	c, err := sqliteSingle(h.Queue).take(ctx, db, h.Promote)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, h.Run(ctx, db, c, polled)
}

func (r sqliteClaimRunner) execute(ctx context.Context, db *sql.DB, c sqliteLease, polled time.Time, handle func(context.Context, int64, []byte) error) error {
	var failure error
	var resume jobrun.Decision
	ran := false
	until, err := jobrun.Guard(ctx, polled, func(tick context.Context) error { return c.renew(tick, db) }, func(work context.Context) {
		ran = true
		resume, failure = r.invoke(work, c, false, func(inner context.Context) error { return handle(inner, c.ID, c.Payload) })
	})
	if !ran {
		return c.unstarted(ctx, db, err)
	}
	if err != nil {
		return c.finish(context.WithoutCancel(ctx), jobrun.Decision{Cause: failure}, err, false)
	}
	if resume.Progress != nil {
		if jobrun.Interrupted(ctx, failure) {
			err = c.save(ctx, until, func(saving context.Context) error { return c.releaseWithProgress(saving, db, resume.Progress) })
			return c.finish(context.WithoutCancel(ctx), jobrun.Decision{}, err, true)
		}
		err = c.save(ctx, until, func(saving context.Context) error { return c.applyDecision(saving, db, resume) })
		return c.finish(context.WithoutCancel(ctx), resume, jobrun.Unsaved(err), false)
	}
	c.kept = resume.Kept
	return r.resolve(ctx, db, c, until, failure, jobrun.Unsaved)
}

// invoke runs while the claim is renewed, or in the handler's transaction.
func (r sqliteClaimRunner) invoke(ctx context.Context, c sqliteLease, tx bool, handle func(context.Context) error) (jobrun.Decision, error) {
	started := false
	resume, failure := r.start(ctx, c, tx, func(inner context.Context) error {
		started = true
		return handle(inner)
	})
	if !started && failure != nil && r.Unstarted != nil {
		r.Unstarted(c.Payload)
	}
	return resume, failure
}

func (r sqliteClaimRunner) start(ctx context.Context, c sqliteLease, tx bool, handle func(context.Context) error) (resume jobrun.Decision, failure error) {
	if jobrun.DefaultAttempt(c.Attempt, c.counts) > r.Attempts {
		return resume, errSQLiteExpired
	}
	if c.late {
		return resume, lateError(c.unclear)
	}
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			failure = fmt.Errorf("job: handler panic: %w", &report.Panic{Value: v, Stack: debug.Stack()})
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
func sqliteDiagnostic(err error) string {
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
