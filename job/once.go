package job

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

// ErrOutcomeUnknown means that a call made with Once may or may not have taken effect. Once
// won't make it again. A job that returns it fails at once, whatever its rules say.
var ErrOutcomeUnknown = jobrun.ErrOutcomeUnknown

const (
	onceCall = time.Minute      // For a caller without a deadline of its own.
	onceMark = 15 * time.Second // To write a mark, and to write what became of it.
	maxKey   = 512
)

type notApplied struct{ error }

func (e notApplied) Unwrap() error  { return e.error }
func (notApplied) NotApplied() bool { return true }

// NotApplied says that a call certainly had no effect, for example because the service
// refused it. Once can then make it again. A timeout or a lost connection proves nothing.
func NotApplied(err error) error {
	if err == nil {
		return nil
	}
	return notApplied{err}
}

// IsNotApplied reports whether an error says that a call certainly had no effect: one from
// NotApplied, or with a NotApplied() bool method that returns true.
func IsNotApplied(err error) bool {
	none, ok := errors.AsType[interface {
		error
		NotApplied() bool
	}](err)
	return ok && none.NotApplied()
}

type outcomeError struct {
	cause error
	key   string
}

func (e *outcomeError) Error() string {
	if e.cause == nil {
		return fmt.Sprintf("%v: an earlier call for %q never reported back", ErrOutcomeUnknown, e.key)
	}
	return fmt.Sprintf("%v: %q: %v", ErrOutcomeUnknown, e.key, e.cause)
}

// Two causes keep a cancelled call from passing for a job that merely stopped early.
func (e *outcomeError) Unwrap() []error {
	if e.cause == nil {
		return []error{ErrOutcomeUnknown}
	}
	return []error{ErrOutcomeUnknown, e.cause}
}

// Once makes a call outside the database at most once for each key, however often a job runs.
// It saves a mark before the call, and another run with the same key finds it:
//
//   - The call returned nil: Once returns nil without calling again.
//   - It returned NotApplied, or an error with a NotApplied() bool method that says so: the
//     mark is removed, and the job's usual retries apply.
//   - Anything else, such as a timeout, a panic or a killed worker: nobody can tell. Once
//     returns ErrOutcomeUnknown until someone settles it.
//
// Name the effect in the key, not the job: "order-mail:123". Make one submission in call, and
// switch off retries in the client it uses. It gets a minute if ctx has no deadline.
//
// Once needs a pool. In a transaction it fails, because a rollback would undo the mark but
// not the call.
func Once(ctx context.Context, db record.DB, key string, call func(context.Context) error) error {
	if err := errors.Join(checkOnce(ctx, db, key, call), ctx.Err()); err != nil {
		return err
	}
	e := effect{db: db, key: key, attempt: rand.Text()}
	holder, finished, err := e.begin(ctx)
	switch {
	case err != nil:
		return fmt.Errorf("job: no mark for %q, so nothing was called: %w", key, err)
	case finished:
		return nil
	case holder != e.attempt:
		return &outcomeError{key: key}
	}
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), e.remove(ctx))
	}
	calling := ctx
	if _, limited := ctx.Deadline(); !limited {
		var cancel context.CancelFunc
		calling, cancel = context.WithTimeout(ctx, onceCall)
		defer cancel()
	}
	err = callOnce(calling, call)
	if err == nil {
		// The effect is there, whether or not this is saved. If it isn't, another run asks.
		if finishErr := e.finish(ctx); finishErr != nil {
			report.Send(context.WithoutCancel(ctx), &openMarkError{key: key, cause: finishErr}, report.Options{Source: "grail.job"})
		}
		return nil
	}
	if IsNotApplied(err) {
		if removeErr := e.remove(ctx); removeErr != nil {
			return errors.Join(err, removeErr)
		}
		return err
	}
	return &outcomeError{key: key, cause: err}
}

// openMarkError's type is all that a production log shows.
type openMarkError struct {
	cause error
	key   string
}

func (e *openMarkError) Error() string {
	return fmt.Sprintf("job: %q took effect, but its mark may still be open: %v", e.key, e.cause)
}

func (e *openMarkError) Unwrap() error { return e.cause }

// A panic can follow the effect, so it leaves as much doubt as a timeout.
func callOnce(ctx context.Context, call func(context.Context) error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			err = fmt.Errorf("panic: %w", &report.Panic{Value: v, Stack: debug.Stack()})
		}
	}()
	return call(ctx)
}

func checkOnce(ctx context.Context, db record.DB, key string, call func(context.Context) error) error {
	if key == "" || len(key) > maxKey || !validText(key) {
		return fmt.Errorf("job: Once needs a key of 1 to %d bytes", maxKey)
	}
	if call == nil || nilHandle(db) {
		return errors.New("job: Once needs a database and a call")
	}
	if _, nested := db.(record.Tx); nested || ctx.Value(sharedTxKey{}) != nil {
		return errors.New("job: Once can't be used in a transaction, use Handle and not HandleTx")
	}
	return nil
}

// sharedTxKey marks the context of application code that runs in a job's transaction.
type sharedTxKey struct{}

func inTransaction(ctx context.Context) context.Context {
	return context.WithValue(ctx, sharedTxKey{}, true)
}

// effect is one attempt at a call. Only the attempt that wrote a mark can change it.
type effect struct {
	db           record.DB
	key, attempt string
}

// begin writes a mark unless there is one, and returns whose it is. A repeated try finds its
// own mark if only the reply was lost.
func (e effect) begin(ctx context.Context) (holder string, finished bool, err error) {
	var id any
	queue := ""
	if current, ok := Current(ctx); ok {
		id, queue = current.JobID, current.Queue
	}
	err = jobrun.Save(ctx, time.Now().Add(onceMark), func(ctx context.Context) error {
		if _, execErr := e.exec(ctx, "INSERT INTO grail_jobs.effects(key,attempt,queue,job_id) VALUES($1,$2,$3,$4) ON CONFLICT(key) DO NOTHING",
			"INSERT INTO grail_jobs_effects(key,attempt,queue,job_id) VALUES(?1,?2,?3,?4) ON CONFLICT(key) DO NOTHING", e.key, e.attempt, queue, id); execErr != nil {
			return execErr
		}
		query := "SELECT attempt,finished_at IS NOT NULL FROM grail_jobs.effects WHERE key=$1"
		if isSQLite(e.db) {
			query = "SELECT attempt,finished_at IS NOT NULL FROM grail_jobs_effects WHERE key=?1"
		}
		return record.ScanRow(ctx, e.db, query, []any{e.key}, &holder, &finished)
	})
	return holder, finished, err
}

func (e effect) finish(ctx context.Context) error {
	return e.settle(ctx, "UPDATE grail_jobs.effects SET finished_at=clock_timestamp() WHERE key=$1 AND attempt=$2",
		"UPDATE grail_jobs_effects SET finished_at="+sqliteNow+" WHERE key=?1 AND attempt=?2")
}

func (e effect) remove(ctx context.Context) error {
	return e.settle(ctx, "DELETE FROM grail_jobs.effects WHERE key=$1 AND attempt=$2 AND finished_at IS NULL",
		"DELETE FROM grail_jobs_effects WHERE key=?1 AND attempt=?2 AND finished_at IS NULL")
}

// settle doesn't depend on the job's claim. It can only ever stop another call, except for
// remove, which knows that there was none.
func (e effect) settle(ctx context.Context, postgres, sqlite string) error {
	return jobrun.Save(ctx, time.Now().Add(onceMark), func(ctx context.Context) error {
		_, err := e.exec(ctx, postgres, sqlite, e.key, e.attempt)
		return err
	})
}

func (e effect) exec(ctx context.Context, postgres, sqlite string, args ...any) (int64, error) {
	if isSQLite(e.db) {
		return e.db.Exec(ctx, sqlite, args...)
	}
	return e.db.Exec(ctx, postgres, args...)
}
