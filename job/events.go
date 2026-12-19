package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/report"
)

// EventKind identifies a queue operation or a phase of one execution attempt.
type EventKind string

const (
	BatchProgress           EventKind = "batch_progress"
	FinishBatch             EventKind = "finish_batch"
	BatchProgressError      EventKind = "batch_progress_error"
	SweepStalledBatches     EventKind = "sweep_stalled_batches"
	ClearFinishedBatches    EventKind = "clear_finished_batches"
	ThreadError             EventKind = "thread_error"
	ChildReady              EventKind = "child_ready"
	ChildExited             EventKind = "child_exited"
	ProcessRegistered       EventKind = "process_registered"
	ProcessStopped          EventKind = "process_stopped"
	ProcessesPruned         EventKind = "processes_pruned"
	Enqueue                 EventKind = "enqueue"
	EnqueueAt               EventKind = "enqueue_at"
	EnqueueAll              EventKind = "enqueue_all"
	EnqueueRecurring        EventKind = "enqueue_recurring"
	RetryFailures           EventKind = "retry_failures"
	DiscardFailures         EventKind = "discard_failures"
	ClearReady              EventKind = "clear_ready"
	DispatchScheduled       EventKind = "dispatch_scheduled"
	ReleaseBlocked          EventKind = "release_blocked"
	ReleaseManyBlocked      EventKind = "release_many_blocked"
	Polling                 EventKind = "polling"
	Claim                   EventKind = "claim"
	Started                 EventKind = "started"
	Completed               EventKind = "completed"
	ContinuationResumed     EventKind = "continuation_resumed"
	ContinuationInterrupted EventKind = "continuation_interrupted"
	StepStarted             EventKind = "step_started"
	StepFinished            EventKind = "step_finished"
	StepSkipped             EventKind = "step_skipped"
	ResumeScheduled         EventKind = "resume_scheduled"
	RetryScheduled          EventKind = "retry_scheduled"
	Failed                  EventKind = "failed"
	Discarded               EventKind = "discarded"
	Interrupted             EventKind = "interrupted"
)

// Execution identifies an attempt, including during decoding and OnStop.
type Execution struct {
	Queue       string
	JobID       int64
	Attempt     int
	Resumptions int
	Priority    int32
	// UTC submission and due times. Zero means unknown.
	EnqueuedAt, ScheduledAt time.Time
}

type executionKey = jobrun.ExecutionKey

// Current reports the innermost active job in a handler's context.
func Current(ctx context.Context) (Execution, bool) {
	e, ok := ctx.Value(executionKey{}).(Execution)
	return e, ok
}

// Event excludes arguments and lease tokens. Cause and Err may contain
// sensitive application data. Cause is the handler or policy error. Err
// records an enqueue, lease or acknowledgement error.
type Event struct {
	Kind          EventKind
	Continuation  *ContinuationEvent
	BatchID       BatchID
	TotalJobs     int64
	PendingJobs   int64
	CompletedJobs int64
	FailedJobs    int64
	CallbackError string // SQLSTATE or a fixed callback failure label.
	ChildPID      int    // OS process ID for ExecSupervisor events.
	ProcessID     int64
	ProcessName   string
	Operation     string // Failing infrastructure operation for ThreadError.
	Execution
	Duration          time.Duration
	Count             int
	Affected          int64
	TaskKey           string
	ConcurrencyDigest string // Hex SHA-256 of the group and key. Omitted by LogEvents.
	Released          bool
	Skipped           bool
	InTransaction     bool
	Rule              string
	RetryQueue        string
	Wait              time.Duration
	Cause             error
	Err               error
}

// Observer runs synchronously. It must be quick, concurrency-safe and avoid
// acquiring worker resources such as a connection from the same pool.
type Observer func(context.Context, Event)

// WithObserver scopes instrumentation to calls made with the returned
// context. A nested observer replaces its parent. Nil disables observation.
func WithObserver(ctx context.Context, observe Observer) context.Context {
	if observe != nil {
		observe = observe.notify
	}
	return context.WithValue(ctx, jobrun.ObserverKey{}, observe)
}

func observer(ctx context.Context) Observer {
	o, _ := ctx.Value(jobrun.ObserverKey{}).(Observer)
	return o
}

func (o Observer) emit(ctx context.Context, e Event) {
	if o != nil {
		o(ctx, e)
	}
}

func (o Observer) notify(ctx context.Context, e Event) {
	defer func() {
		if recover() != nil {
			slog.ErrorContext(ctx, "job observer panicked", "event", e.Kind, "queue", e.Queue)
		}
	}()
	if r, _ := ctx.Value(registrationKey{}).(*registration); r != nil {
		e.ProcessID = r.id
	}
	// Observers may inspect the execution but cannot mutate a live step.
	if ctx.Value(continuationKey{}) != nil {
		ctx = context.WithValue(ctx, continuationKey{}, (*continuation)(nil))
	}
	o(ctx, e)
}

// WithLogging sends job events and error reports to logger (defaulting to
// slog.Default). It replaces the observer and the "log" report subscriber.
// Extra fields extend the report allowlist for all reports on this context.
func WithLogging(ctx context.Context, logger *slog.Logger, extraFields ...string) context.Context {
	if logger == nil {
		logger = slog.Default()
	}
	// Match the numeric fields in LogEvents even though report.Fields is text.
	numeric := []string{"attempt", "job_id", "process_id"}
	fields := []string{"queue", "operation", "request_id"}
	for _, key := range extraFields {
		if !slices.Contains(fields, key) && !slices.Contains(numeric, key) {
			fields = append(fields, key)
		}
	}
	ctx = report.WithSubscriber(ctx, "log", func(ctx context.Context, e report.Event) {
		var attrs []any
		for _, key := range numeric {
			if n, err := strconv.ParseInt(e.Fields[key], 10, 64); err == nil {
				attrs = append(attrs, slog.Int64(key, n))
			}
		}
		report.Log(logger.With(attrs...), fields...)(ctx, e)
	})
	return WithObserver(ctx, LogEvents(logger))
}

// LogEvents writes structured events without formatting error messages,
// arguments or stack traces. A nil logger uses the default logger.
func LogEvents(logger *slog.Logger) Observer {
	if logger == nil {
		logger = slog.Default()
	}
	return func(ctx context.Context, e Event) {
		level := e.logLevel()
		if !logger.Enabled(ctx, level) {
			return
		}
		attrs := []slog.Attr{slog.String("event", string(e.Kind))}
		// Claim precedes decoding and may still have the polling caller’s environment.
		if id := CurrentEnvironment(ctx).RequestID; id != "" && e.Kind != Claim {
			attrs = append(attrs, slog.String("request_id", id))
		}
		if e.Operation != "" {
			attrs = append(attrs, slog.String("operation", e.Operation))
		}
		if e.ChildPID != 0 {
			attrs = append(attrs, slog.Int("pid", e.ChildPID))
		}
		if e.ProcessID != 0 {
			attrs = append(attrs, slog.Int64("process_id", e.ProcessID))
		}
		if e.ProcessName != "" {
			attrs = append(attrs, slog.String("process", e.ProcessName))
		}
		if e.Queue != "" {
			attrs = append(attrs, slog.String("queue", e.Queue))
		}
		if e.Duration > 0 {
			attrs = append(attrs, slog.Duration("duration", e.Duration))
		}
		if e.InTransaction {
			attrs = append(attrs, slog.Bool("in_transaction", true))
		}
		if e.Skipped && e.TaskKey == "" {
			attrs = append(attrs, slog.Bool("skipped", true))
		}
		if e.TaskKey != "" {
			attrs = append(attrs, slog.String("task", e.TaskKey), slog.Bool("skipped", e.Skipped))
		}
		if e.BatchID != 0 {
			attrs = append(attrs, slog.Int64("batch_id", int64(e.BatchID)))
		}
		switch e.Kind {
		case BatchProgress, FinishBatch, BatchProgressError:
			if e.Affected > 0 {
				attrs = append(attrs, slog.Int64("affected", e.Affected))
			}
			if e.Err == nil {
				attrs = append(attrs, slog.Int64("total_jobs", e.TotalJobs), slog.Int64("pending_jobs", e.PendingJobs),
					slog.Int64("completed_jobs", e.CompletedJobs), slog.Int64("failed_jobs", e.FailedJobs))
			}
			if e.CallbackError != "" {
				attrs = append(attrs, slog.String("callback_error", e.CallbackError))
			}
		}
		attrs = e.appendJobAttrs(attrs)
		logger.LogAttrs(ctx, level, "job", attrs...)
	}
}

func observeEnqueue(ctx context.Context, queue string, count int, kind EventKind, nested bool) func(*Options, *error) {
	o := observer(ctx)
	if o == nil {
		return func(*Options, *error) {}
	}
	start := time.Now()
	reported := false
	return func(opts *Options, err *error) {
		if reported {
			return
		}
		reported = true
		if kind == Enqueue && !opts.At.IsZero() {
			kind = EnqueueAt
		}
		e := Event{Kind: kind, Execution: Execution{Queue: queue, ScheduledAt: opts.At, Priority: opts.Priority}, Count: count, InTransaction: nested, BatchID: opts.Batch, Duration: time.Since(start), Err: *err}
		if *err == ErrAborted {
			e.Skipped, e.Count, e.Err = true, 0, nil
		}
		if v := recover(); v != nil {
			e.Err = errors.New("job: panic during enqueue")
			o.emit(ctx, e)
			panic(v)
		}
		o.emit(ctx, e)
	}
}

func observeChange(ctx context.Context, db any, queue Admin, kind EventKind, count int) func(*int64, *error) {
	o := observer(ctx)
	if o == nil {
		return func(*int64, *error) {}
	}
	_, nested := db.(pgx.Tx)
	start := time.Now()
	return func(n *int64, err *error) {
		o.emit(ctx, Event{Kind: kind, Execution: Execution{Queue: string(queue)}, Count: count, Affected: *n, Err: *err, Duration: time.Since(start), InTransaction: nested})
	}
}

// runPoll covers the whole worker call, including any handler execution.
// Preserve the worker's panic policy and keep panic values out of event data.
func runPoll(ctx context.Context, poll Poll) (worked bool, err error) {
	o := observer(ctx)
	if o == nil && !report.Enabled(ctx) {
		return poll(ctx)
	}
	ctx = operationContext(ctx)
	start := time.Now()
	defer func() {
		e := Event{Kind: Polling, Duration: time.Since(start), Err: err}
		if worked {
			e.Count = 1
		}
		if v := recover(); v != nil {
			e.Err = errors.New("job: panic during poll")
			o.emit(ctx, e)
			if cause, ok := v.(error); ok {
				e.Err = cause
			}
			threadError(ctx, "poll", e)
			panic(v)
		}
		o.emit(ctx, e)
		if err != nil && jobrun.Attempt(err) == nil {
			threadError(ctx, "poll", e)
		}
	}()
	return poll(ctx)
}

// observeClaim times a poll across any admission-only pages. Idle polls are
// silent. A failed transaction after execution starts belongs to Interrupted.
func observeClaim(ctx context.Context) func(string, claim, bool, error) {
	o := observer(ctx)
	if o == nil {
		return func(string, claim, bool, error) {}
	}
	start := time.Now()
	return func(queue string, c claim, provisional bool, err error) {
		e := Event{Kind: Claim, Execution: Execution{Queue: queue}, Duration: time.Since(start), InTransaction: provisional, Err: err}
		eventCtx := ctx
		if err == nil {
			e.Execution, e.Count = c.execution(queue), 1
			eventCtx = context.WithValue(ctx, executionKey{}, e.Execution)
		}
		o.emit(eventCtx, e)
	}
}

// attemptResult travels across the transaction boundary so a failed commit
// can never be reported as a completed job or a scheduled retry.
type attemptResult struct {
	environmentErr error
	ctx            context.Context
	start          time.Time
	result         resolution
	progress       *Event
	nested         bool
	committed      bool
	finished       bool
}

func beginAttempt(ctx context.Context, queue string, c claim) attemptResult {
	ctx, err := restoreEnvironment(ctx, c.environment)
	// Nested queue polls must never operate on the outer handler's steps.
	if ctx.Value(continuationKey{}) != nil {
		ctx = context.WithValue(ctx, continuationKey{}, (*continuation)(nil))
	}
	if r, _ := ctx.Value(registrationKey{}).(*registration); r != nil {
		r.active.Add(1)
	}
	execution := c.execution(queue)
	ctx = context.WithValue(ctx, executionKey{}, execution)
	ctx = jobrun.AttemptContext(ctx, queue, c.id, c.attempt, CurrentEnvironment(ctx).RequestID)
	observer(ctx).emit(ctx, Event{Kind: Started, Execution: execution})
	return attemptResult{ctx: ctx, environmentErr: err, start: time.Now()}
}

// A transaction callback may panic after the database has already committed.
// Preserve that panic while still recording exactly one outcome and freeing
// the supervised worker slot.
func (a *attemptResult) unwind() {
	if a.ctx == nil || a.finished {
		return
	}
	if a.committed {
		a.finish(nil)
	} else {
		a.finish(errors.New("job: attempt exited before acknowledgement"))
	}
}

func (a *attemptResult) finish(storage error) error {
	if a.ctx == nil {
		return storage
	}
	if storage == errGraceExpired {
		a.result = resolution{action: interrupted}
		storage = nil
	}
	a.finished = true
	if r, _ := a.ctx.Value(registrationKey{}).(*registration); r != nil {
		r.active.Add(-1)
	}
	r := a.result
	execution, _ := Current(a.ctx)
	e := Event{Execution: execution, Duration: time.Since(a.start), Rule: r.rule, InTransaction: a.nested, Cause: r.cause, Err: storage}
	switch {
	case storage != nil || r.action == interrupted:
		e.Kind = Interrupted
	case r.action == discard:
		e.Kind = Discarded
	case r.action == park:
		e.Kind = Failed
	case r.action == reschedule:
		e.Kind = RetryScheduled
		if r.progress != nil {
			e.Kind = ResumeScheduled
		}
		e.Wait = r.wait
		e.RetryQueue = r.queue
		if e.RetryQueue == "" {
			e.RetryQueue = e.Queue
		}
	default:
		e.Kind = Completed
	}
	ctx := context.WithoutCancel(a.ctx)
	var err error
	if e.Kind != Discarded && e.Kind != ResumeScheduled {
		err = jobrun.Finish(ctx, r.cause, storage, e.Kind == Failed)
	}
	o := observer(ctx)
	if storage == nil && a.progress != nil {
		e.BatchID = a.progress.BatchID
	}
	o.emit(ctx, e)
	if e.BatchID != 0 {
		progress := *a.progress
		progress.Execution, progress.InTransaction = execution, a.nested
		o.emit(ctx, progress)
	}
	return err
}

func (e Event) logLevel() slog.Level {
	level := slog.LevelInfo
	if e.Kind == Failed || e.Kind == BatchProgressError || e.Err != nil || (e.Kind == StepFinished && e.Cause != nil) {
		level = slog.LevelError
	} else if e.Kind == Polling || e.Kind == SweepStalledBatches && e.Count == 0 || e.Kind == ReleaseManyBlocked && e.Affected == 0 {
		level = slog.LevelDebug
	} else if e.Kind == RetryScheduled || e.Kind == SweepStalledBatches && int64(e.Count) > e.Affected {
		level = slog.LevelWarn
	}
	return level
}

func (e Event) appendJobAttrs(attrs []slog.Attr) []slog.Attr {
	if e.JobID != 0 {
		attrs = append(attrs, slog.Int64("job_id", e.JobID))
	}
	if e.Attempt != 0 {
		attrs = append(attrs, slog.Int("attempt", e.Attempt))
	}
	switch e.Kind {
	case RetryFailures, DiscardFailures, ClearReady, ProcessesPruned, DispatchScheduled, ReleaseManyBlocked, SweepStalledBatches, ClearFinishedBatches:
		attrs = append(attrs, slog.Int64("affected", e.Affected))
	}
	if e.Kind == ReleaseBlocked {
		attrs = append(attrs, slog.Bool("released", e.Released))
	}
	if e.Count > 0 || e.Kind == Polling {
		attrs = append(attrs, slog.Int("count", e.Count))
	}
	if info := e.Continuation; info != nil {
		attrs = append(attrs, slog.Int("completed_steps", info.CompletedSteps))
		if info.LastCompleted != "" {
			attrs = append(attrs, slog.String("last_completed_step", info.LastCompleted))
		}
		if info.Step != "" {
			attrs = append(attrs, slog.String("step", info.Step))
		}
		if info.Resumed {
			attrs = append(attrs, slog.Bool("step_resumed", true))
		}
		if info.Reason != "" {
			attrs = append(attrs, slog.String("interrupt_reason", string(info.Reason)))
		}
	}
	if e.Resumptions > 0 {
		attrs = append(attrs, slog.Int("resumptions", e.Resumptions))
	}
	if e.Attempt > 0 {
		attrs = append(attrs, slog.Int("priority", int(e.Priority)))
	}
	if !e.EnqueuedAt.IsZero() {
		attrs = append(attrs, slog.Time("enqueued_at", e.EnqueuedAt))
	}
	if !e.ScheduledAt.IsZero() {
		attrs = append(attrs, slog.Time("scheduled_at", e.ScheduledAt))
	}
	if e.Rule != "" {
		attrs = append(attrs, slog.String("rule", e.Rule))
	}
	if e.Kind == RetryScheduled || e.Kind == ResumeScheduled {
		attrs = append(attrs, slog.String("retry_queue", e.RetryQueue), slog.Duration("wait", e.Wait))
	}
	if e.Cause != nil {
		attrs = append(attrs, slog.String("cause_type", fmt.Sprintf("%T", e.Cause)))
	}
	if e.Err != nil {
		attrs = append(attrs, slog.String("error_type", fmt.Sprintf("%T", e.Err)))
	}
	return attrs
}
