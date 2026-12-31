package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strconv"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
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
	Deferred                EventKind = "deferred" // The handler returned WaitUntil.
	Failed                  EventKind = "failed"
	Discarded               EventKind = "discarded"
	Interrupted             EventKind = "interrupted"
)

// Execution identifies an attempt, including during decoding and OnStop.
type Execution struct {
	// UTC submission and due times. Zero means unknown.
	EnqueuedAt, ScheduledAt time.Time
	Queue                   string
	JobID                   int64
	Attempt                 int
	Resumptions             int
	Priority                int32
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
	Err   error
	Cause error
	// Step events omit cursor data because it can contain application values.
	Step              string
	LastCompleted     string
	Reason            string // "pause", "stopping" or "isolating" on cooperative interruption.
	RetryQueue        string
	Rule              string
	Kind              EventKind
	CallbackError     string // SQLSTATE or a fixed callback failure label.
	ConcurrencyDigest string // Hex SHA-256 of the group and key. Omitted by LogEvents.
	TaskKey           string
	ProcessName       string
	Operation         string // Failing infrastructure operation for ThreadError.
	Execution
	FailedJobs     int64
	PendingJobs    int64
	Count          int
	CompletedSteps int
	Affected       int64
	ProcessID      int64
	ChildPID       int // OS process ID for ExecSupervisor events.
	BatchID        BatchID
	TotalJobs      int64
	Wait           time.Duration
	CompletedJobs  int64
	Duration       time.Duration
	InTransaction  bool
	Skipped        bool
	Resumed        bool
	Released       bool
}

// Observer runs synchronously. It must be quick, concurrency-safe and avoid
// acquiring worker resources such as a connection from the same pool.
type Observer func(context.Context, Event)

// WithObserver scopes instrumentation to calls made with the returned
// context. A nested observer replaces its parent. Nil disables observation.
func WithObserver(ctx context.Context, observe Observer) context.Context {
	var maintenance jobrun.MaintenanceObserver
	if observe != nil {
		observe = observe.notify
		maintenance.Pruned = func(ctx context.Context, n int64, err error) {
			observe(ctx, Event{Kind: ProcessesPruned, Affected: n, Err: err})
		}
		maintenance.Cleared = func(ctx context.Context, size int, n int64, err error, elapsed time.Duration, nested bool) {
			observe(ctx, Event{Kind: ClearFinishedBatches, Count: size, Affected: n, Err: err, Duration: elapsed, InTransaction: nested})
		}
	}
	ctx = context.WithValue(ctx, jobrun.MaintenanceKey{}, maintenance)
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

// recoverObserver is deferred around an observer, which mustn't stop the service.
func recoverObserver(ctx context.Context, e Event) {
	if v := recover(); v != nil {
		assert.Rethrow(v)
		slog.ErrorContext(ctx, "job observer panicked", "event", e.Kind, "queue", e.Queue)
	}
}

func (o Observer) notify(ctx context.Context, e Event) {
	defer recoverObserver(ctx, e)
	if r, _ := ctx.Value(registrationKey{}).(*registration); r != nil {
		e.ProcessID = r.id
	}
	// Observers may inspect the execution but cannot mutate a live step.
	if ctx.Value(continuationKey{}) != nil {
		ctx = context.WithValue(ctx, continuationKey{}, (*continuation)(nil))
	}
	if line := held(ctx); line != nil && e.Kind == Claim && e.Err != nil {
		line.claimFailed(e)
	}
	o(ctx, e)
}

// WithLogging sends job events and error reports to logger (defaulting to
// slog.Default). It replaces the observer and the "log" report subscriber.
// Extra fields extend the report allowlist for all reports on this context.
//
// A service that can't do its work, such as a worker without a database, writes one line for
// each try: the report. An observer still gets all the events, and LogEvents writes those
// with the same error at the debug level.
func WithLogging(ctx context.Context, logger *slog.Logger, extraFields ...string) context.Context {
	if logger == nil {
		logger = slog.Default()
	}
	// Match the numeric fields in LogEvents even though report.Fields is text.
	numeric := []string{"attempt", "job_id", "process_id"}
	fields := []string{"queue", "operation", "process", "task", "request_id"}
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
		if line := held(ctx); line != nil {
			line.reportLogged(e.Err)
		}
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
		line := held(ctx)
		if line == nil || !e.logsElsewhere() {
			logEvent(ctx, logger, e, e.logLevel())
			return
		}
		line.keep(e.Err, func(elsewhere bool) {
			defer recoverObserver(ctx, e)
			level := e.logLevel()
			if elsewhere {
				level = slog.LevelDebug
			}
			logEvent(ctx, logger, e, level)
		})
	}
}

func logEvent(ctx context.Context, logger *slog.Logger, e Event, level slog.Level) {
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
	attrs = e.appendBatchAttrs(attrs)
	attrs = e.appendJobAttrs(attrs)
	logger.LogAttrs(ctx, level, "job", attrs...)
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
		if errtree.Exact(*err, ErrAborted) {
			e.Skipped, e.Count, e.Err = true, 0, nil
		}
		if v := recover(); v != nil {
			assert.Rethrow(v)
			e.Err = errors.New("job: panic during enqueue")
			o.emit(ctx, e)
			//grail:panic propagate the original callback panic after reporting it
			panic(v)
		}
		o.emit(ctx, e)
	}
}

// panicked is a panic for an error report. Call it while recovering, for the stack.
func panicked(during string, v any) error {
	return fmt.Errorf("job: panic during %s: %w", during, &report.Panic{Value: v, Stack: debug.Stack()})
}

// runPoll covers the whole worker call, including any handler execution.
// Preserve the worker's panic policy and keep panic values out of event data.
func runPoll(ctx context.Context, poll Poll) (worked bool, err error) {
	o := observer(ctx)
	if o == nil && !report.Enabled(ctx) {
		return poll(ctx)
	}
	ctx = operationContext(ctx)
	inner, line := hold(ctx)
	var sent error
	defer func() { line.release(sent) }()
	start := time.Now()
	defer func() {
		e := Event{Kind: Polling, Duration: time.Since(start), Err: err}
		if worked {
			e.Count = 1
		}
		if v := recover(); v != nil {
			assert.Rethrow(v)
			e.Err = errors.New("job: panic during poll")
			o.emit(ctx, e)
			e.Err = panicked("poll", v) // The report has the value, and the event above doesn't.
			sent = e.Err
			if cause, ok := v.(error); ok {
				sent = cause // The queue may have logged this one already.
			}
			pollFailed(ctx, line, e, sent)
			//grail:panic propagate the original callback panic after reporting it
			panic(v)
		}
		o.emit(ctx, e)
		if err != nil && jobrun.Attempt(err) == nil {
			pollFailed(ctx, line, e, err)
			sent = err
		}
	}()
	return poll(inner)
}

// pollFailed names the queue whose claim failed, if the cause came from one.
func pollFailed(ctx context.Context, line *heldLine, e Event, cause error) {
	if queue := line.queue(cause); queue != "" {
		e.Queue = queue
		if report.Enabled(ctx) {
			ctx = report.WithFields(ctx, report.Fields{"queue": queue})
		}
	}
	threadError(ctx, "poll", e)
}

// logsElsewhere reports whether another line may have the event's error. LogEvents holds the
// event's line until that's certain.
func (e Event) logsElsewhere() bool {
	return e.Err != nil && slices.Contains([]EventKind{
		ThreadError, Claim, DispatchScheduled, ReleaseManyBlocked, SweepStalledBatches,
		ProcessesPruned, ClearFinishedBatches, EnqueueRecurring,
	}, e.Kind)
}

// A step that puts its job back hasn't failed.
func (e Event) stepFailed() bool {
	_, waits := jobrun.Deferral(e.Cause)
	return e.Kind == StepFinished && e.Cause != nil && (!waits || errors.Is(e.Cause, ErrOutcomeUnknown))
}

func (e Event) logLevel() slog.Level {
	level := slog.LevelInfo
	if e.Kind == Polling {
		// A failed poll has a thread_error too, or the outcome of its job.
		level = slog.LevelDebug
	} else if e.Kind == Failed || e.Kind == BatchProgressError || e.Err != nil || e.stepFailed() {
		level = slog.LevelError
	} else if e.Kind == SweepStalledBatches && e.Count == 0 || e.Kind == ReleaseManyBlocked && e.Affected == 0 {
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
	// Batch operations report a count even when no row matched.
	if slices.Contains([]EventKind{
		RetryFailures, DiscardFailures, ClearReady, ProcessesPruned,
		DispatchScheduled, ReleaseManyBlocked, SweepStalledBatches, ClearFinishedBatches,
	}, e.Kind) {
		attrs = append(attrs, slog.Int64("affected", e.Affected))
	}
	if e.Kind == ReleaseBlocked {
		attrs = append(attrs, slog.Bool("released", e.Released))
	}
	if e.Count > 0 || e.Kind == Polling {
		attrs = append(attrs, slog.Int("count", e.Count))
	}
	if slices.Contains([]EventKind{StepStarted, StepFinished, StepSkipped, ContinuationResumed, ContinuationInterrupted}, e.Kind) {
		attrs = append(attrs, slog.Int("completed_steps", e.CompletedSteps))
		if e.LastCompleted != "" {
			attrs = append(attrs, slog.String("last_completed_step", e.LastCompleted))
		}
		if e.Step != "" {
			attrs = append(attrs, slog.String("step", e.Step))
		}
		if e.Resumed {
			attrs = append(attrs, slog.Bool("step_resumed", true))
		}
		if e.Reason != "" {
			attrs = append(attrs, slog.String("interrupt_reason", e.Reason))
		}
	}
	return e.appendAttemptAttrs(attrs)
}
func (e Event) appendAttemptAttrs(attrs []slog.Attr) []slog.Attr {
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
	if e.Kind == RetryScheduled || e.Kind == ResumeScheduled || e.Kind == Deferred {
		attrs = append(attrs, slog.String("retry_queue", e.RetryQueue), slog.Duration("wait", e.Wait))
	}
	if e.Cause != nil {
		attrs = append(attrs, slog.String("cause_type", fmt.Sprintf("%T", e.Cause)))
	}
	if e.Err != nil {
		attrs = append(attrs, slog.String("error_type", fmt.Sprintf("%T", e.Err)))
	}
	switch {
	case e.Cause != nil && e.Err != nil:
		attrs = errtree.AppendCauses(attrs, errors.Join(e.Cause, e.Err))
	case e.Cause != nil:
		attrs = errtree.AppendCauses(attrs, e.Cause)
	case e.Err != nil:
		attrs = errtree.AppendCauses(attrs, e.Err)
	}
	return attrs
}

func (e Event) appendBatchAttrs(attrs []slog.Attr) []slog.Attr {
	if e.Skipped && e.TaskKey == "" {
		attrs = append(attrs, slog.Bool("skipped", true))
	}
	if e.TaskKey != "" {
		attrs = append(attrs, slog.String("task", e.TaskKey), slog.Bool("skipped", e.Skipped))
	}
	if e.BatchID != 0 {
		attrs = append(attrs, slog.Int64("batch_id", int64(e.BatchID)))
	}
	if e.Kind == BatchProgress || e.Kind == FinishBatch || e.Kind == BatchProgressError {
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
	return attrs
}
