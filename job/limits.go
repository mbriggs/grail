package job

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/record"
)

// limits end calls to a PostgreSQL server that has gone silent. Without one, a paused server
// or a lost network holds a goroutine and its connection until TCP gives up, which can take
// hours. A job's handler and a custom Poll have no limit.
//
// SQLite has none. No server can go silent there, and a claim may wait for a long job that
// holds the only writer.
type limits struct {
	call time.Duration // One of the package's own queries, such as a claim.
	app  time.Duration // A step that can run an application's hooks or wait for a table.
	save time.Duration // The result of a finished handler. Zero is until its claim runs out.
}

// saveUntil leaves at least five seconds, even at the very end of a claim. The token refuses
// a late save if another worker has the job by then.
func (l limits) saveUntil(claim time.Time) time.Time {
	if l.save != 0 {
		return time.Now().Add(l.save)
	}
	if least := time.Now().Add(5 * time.Second); claim.Before(least) {
		return least
	}
	return claim
}

type limitsKey struct{} // Lets a test shorten them.

func limitsFor(ctx context.Context) limits {
	if l, ok := ctx.Value(limitsKey{}).(limits); ok {
		return l
	}
	return limits{call: 15 * time.Second, app: time.Minute}
}

var errSilent = errors.New("job: no answer from the database")

// timeoutError's type is all that a production log shows.
type timeoutError struct {
	err    error
	after  time.Duration
	unused bool // The claim's transaction never started.
}

func (e *timeoutError) Error() string {
	if e.unused {
		return fmt.Sprintf("job: no transaction started in %v, the pool may have no free connection: %v", e.after, e.err)
	}
	return fmt.Sprintf("%v in %v: %v", errSilent, e.after, e.err)
}

func (e *timeoutError) Unwrap() []error { return []error{context.DeadlineExceeded, e.err} }

func limitCall(ctx context.Context, after time.Duration, call func(context.Context) error) error {
	ctx, cancel := context.WithTimeoutCause(ctx, after, errSilent)
	defer cancel()
	err := call(ctx)
	if err != nil && errors.Is(context.Cause(ctx), errSilent) {
		return &timeoutError{err: err, after: after}
	}
	return err
}

// claimLimit covers a claim and what follows its handler, but not a handler that runs in the
// claim's transaction.
type claimLimit struct {
	timer   *time.Timer
	cancels []context.CancelCauseFunc
	after   time.Duration
	begun   bool
	running bool
	lifted  bool // A caller's transaction has none.
}

// limitClaim runs a claim's transaction on db. Its context ends when the claim takes too
// long, and the transaction with it. A handler in it gets the caller's context instead.
//
// In a caller's transaction there is no limit. The caller owns the deadline and the commit,
// and commit callbacks can use the context long after the claim has returned.
func limitClaim[T any](ctx context.Context, db record.DB, transaction func(context.Context, *claimLimit) (T, error)) (T, error) {
	if _, nested := db.(record.Tx); nested {
		return transaction(ctx, &claimLimit{lifted: true})
	}
	l := new(claimLimit)
	inner := l.within(ctx)
	l.start(limitsFor(ctx).call)
	defer func() {
		l.timer.Stop()
		l.cancel(nil)
	}()
	v, err := transaction(inner, l)
	if err != nil && errors.Is(context.Cause(inner), errSilent) {
		return v, &timeoutError{err: err, after: l.after, unused: !l.begun}
	}
	return v, err
}

// within returns a context that ends with the limit, or once the transaction is over and its
// commit callbacks have run. Call it only while the timer is stopped.
func (l *claimLimit) within(ctx context.Context) context.Context {
	if l.lifted {
		return ctx
	}
	inner, cancel := context.WithCancelCause(ctx)
	l.cancels = append(l.cancels, cancel)
	return inner
}

func (l *claimLimit) cancel(cause error) {
	for _, cancel := range l.cancels {
		cancel(cause)
	}
}

func (l *claimLimit) start(after time.Duration) {
	if l.lifted {
		return
	}
	l.after, l.running = after, true
	l.timer = time.AfterFunc(after, func() { l.cancel(errSilent) })
}

// stop fails if the limit has passed, even if its timer hasn't cancelled anything yet.
func (l *claimLimit) stop() error {
	if l.lifted {
		return nil
	}
	if !l.timer.Stop() {
		l.cancel(errSilent)
		return errSilent
	}
	l.running = false
	return nil
}

// run lifts the limit for a handler, and then limits what follows, up to the commit. It
// doesn't start the handler if the claim was too late.
func (l *claimLimit) run(ctx context.Context, handler func() error) error {
	if err := l.stop(); err != nil {
		return err
	}
	err := handler()
	if !l.running { // The handler's own savepoint may have started it.
		l.start(limitsFor(ctx).app)
	}
	return err
}
