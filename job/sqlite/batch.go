package sqlitejob

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// BatchCallback describes an independent delivery of the final counts.
type BatchCallback struct {
	Queue       Queue[job.BatchResult]
	Priority    int32
	At          time.Time
	Concurrency job.Concurrency
	// RequireProducer defers the selected pair to BatchCallbacks.
	RequireProducer bool
	arguments       *jsontext.Value
}

// Callback snapshots additional arguments for a typed notification.
func Callback[T any](q Queue[job.BatchNotification[T]], args T, opts job.Options) (BatchCallback, error) {
	if !jobrun.ValidQueue(string(q)) || opts.Batch != 0 {
		return BatchCallback{}, errSchedule
	}
	raw, err := jobrun.Encode(args)
	if err != nil {
		return BatchCallback{}, err
	}
	data := jsontext.Value(raw)
	return BatchCallback{Queue: Queue[job.BatchResult](q), Priority: opts.Priority, At: opts.At, Concurrency: opts.Concurrency, arguments: &data}, nil
}

type BatchOptions struct {
	Description                    string
	Metadata                       any
	OnSuccess, OnFailure, OnFinish BatchCallback
}

type callback struct {
	RequireProducer    bool `json:",omitzero"`
	Queue              string
	Priority           int32
	Due                *int64         `json:",omitzero"`
	Arguments          jsontext.Value `json:",omitzero"`
	Digest             []byte
	Capacity, Duration int64
	Discard            bool
}

func (cb BatchCallback) spec() (callback, error) {
	var c callback
	if cb == (BatchCallback{}) {
		return c, nil
	}
	c.Queue = string(cb.Queue)
	if !jobrun.ValidQueue(c.Queue) || cb.At.Year() < 1 || cb.At.Year() > 9999 {
		return c, errSchedule
	}
	c.RequireProducer = cb.RequireProducer
	c.Priority = cb.Priority
	if cb.arguments != nil {
		c.Arguments = *cb.arguments
	}
	if !cb.At.IsZero() {
		due := cb.At.UnixMilli()
		if cb.At.Nanosecond()%1000000 != 0 {
			due++
		}
		c.Due = &due
	}
	if cb.Concurrency != (job.Concurrency{}) {
		limit, err := jobrun.Concurrency(cb.Concurrency).Normalize()
		if err != nil {
			return c, err
		}
		c.Digest = limit.Digest(c.Queue)
		c.Capacity = int64(limit.Limit)
		c.Duration = limit.Duration.Milliseconds()
		if limit.Duration%time.Millisecond != 0 {
			c.Duration++
		}
		c.Discard = limit.DiscardOnConflict
	}
	return c, nil
}

// StartBatch creates the batch and all initial members atomically.
// Inside a managed transaction it uses a savepoint.
func StartBatch(ctx context.Context, db record.DB, opts BatchOptions, add func(record.Tx, job.BatchID) error) (job.BatchID, error) {
	var id job.BatchID
	err := writeTransaction(ctx, db, func(tx *sqlite.Tx) error {
		var startErr error
		id, startErr = start(ctx, tx, opts, add)
		return startErr
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func start(ctx context.Context, tx *sqlite.Tx, opts BatchOptions, add func(record.Tx, job.BatchID) error) (job.BatchID, error) {
	if !utf8.ValidString(opts.Description) || strings.ContainsRune(opts.Description, 0) {
		return 0, job.ErrSerialization
	}
	meta, err := jobrun.Encode(opts.Metadata)
	if err != nil {
		return 0, err
	}
	var specs [3]callback
	for i, cb := range []BatchCallback{opts.OnSuccess, opts.OnFailure, opts.OnFinish} {
		specs[i], err = cb.spec()
		if err != nil {
			return 0, err
		}
	}
	data, err := json.Marshal(specs, wirejson.Stored())
	if err != nil {
		return 0, err
	}
	env, err := environment(ctx)
	if err != nil {
		return 0, err
	}
	var id job.BatchID
	if scanErr := tx.QueryRowContext(ctx, "INSERT INTO grail_jobs_batches(description,metadata,callbacks,environment) VALUES(?,?,?,?) RETURNING id", opts.Description, meta, data, env).Scan(&id); scanErr != nil {
		return 0, scanErr
	}
	if add != nil {
		if addErr := add(tx, id); addErr != nil {
			return 0, addErr
		}
	}
	if _, execErr := tx.ExecContext(ctx, "UPDATE grail_jobs_batches SET started_at="+nowSQL+",retry_at="+nowSQL+" WHERE id=?", id); execErr != nil {
		return 0, execErr
	}
	_, err = finish(ctx, tx, id)
	return id, err
}

// The selected outcome can change when a late member joins. Check it again
// under the writer lock, even when the page reader saw a drained batch.
const (
	dueBatch = jobrun.SQLiteResolved + " AND retry_at<=" + nowSQL
	drained  = dueBatch + " AND NOT " + jobrun.SQLiteNeedsProducer
)

func finish(ctx context.Context, tx *sqlite.Tx, id job.BatchID) (bool, error) {
	result, err := finishBatch(ctx, tx, id, nil)
	assert.That(!result.finished || result.failure == nil, "sqlitejob: failed callbacks marked complete")
	return result.finished, err
}

// A rejected callback pair commits the retry time. Keep its failure
// separate from transaction errors that must abort the whole attempt.
type completion struct {
	failure  error
	finished bool
}

func finishBatch(ctx context.Context, tx *sqlite.Tx, id job.BatchID, producers map[string]CallbackProducer) (completion, error) {
	filter := drained
	if producers != nil {
		filter = dueBatch + " AND " + jobrun.SQLiteNeedsProducer
	}
	var b job.BatchResult
	var data, env []byte
	var stamp int64
	err := tx.QueryRowContext(ctx, "UPDATE grail_jobs_batches SET finished_at="+nowSQL+",callback_error='' WHERE id=? AND "+filter+" RETURNING id,description,metadata,total,total-failed,failed,finished_at,callbacks,environment", id).Scan(&b.ID, &b.Description, &b.Metadata, &b.Total, &b.Completed, &b.Failed, &stamp, &data, &env)
	if errors.Is(err, sql.ErrNoRows) {
		return completion{}, nil
	}
	if err != nil {
		return completion{}, err
	}
	if err = jobrun.CheckCounts(b.Total, 0, b.Completed, b.Failed); err != nil {
		return completion{}, err
	}
	b.FinishedAt = time.UnixMilli(stamp).UTC()
	var specs [3]callback
	if err = json.Unmarshal(data, &specs, wirejson.Stored()); err != nil {
		return completion{}, err
	}
	outcome := specs[0]
	if b.Failed > 0 {
		outcome = specs[1]
	}
	err = sqlite.TransactionFunc(ctx, tx, func(child *sqlite.Tx) error {
		return enqueuePair(ctx, child, b, env, producers, outcome, specs[2])
	})
	if err == nil {
		return completion{finished: true}, observeBatchFinish(ctx, tx, b, "")
	}
	result := completion{failure: err}
	// Do not retain potentially sensitive SQL diagnostics or serialized arguments.
	_, err = tx.ExecContext(ctx, "UPDATE grail_jobs_batches SET finished_at=NULL,callback_error='enqueue failed',retry_at="+nowSQL+"+3000 WHERE id=?", id)
	if err != nil {
		return completion{}, err
	}
	return result, observeBatchFinish(ctx, tx, b, "enqueue failed")
}

func observeBatchFinish(ctx context.Context, tx *sqlite.Tx, b job.BatchResult, failure string) error {
	o := observer(ctx)
	if o == nil {
		return nil
	}
	e := job.Event{Kind: job.FinishBatch, BatchID: b.ID, TotalJobs: b.Total, CompletedJobs: b.Completed, FailedJobs: b.Failed}
	if failure != "" {
		e.Kind, e.CallbackError = job.BatchProgressError, failure
	}
	return tx.AfterCommit(func() { o(context.WithoutCancel(ctx), e) })
}

func (c callback) enqueue(ctx context.Context, tx *sqlite.Tx, b job.BatchResult, env []byte) error {
	if c.Queue == "" {
		return nil
	}
	payload, err := c.payload(b)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO grail_jobs_pending(queue,payload,available_at,priority,key_digest,capacity,duration_ms,discard_conflict,environment)
 VALUES(?,?,coalesce(?,`+nowSQL+`),?,?,?,?,?,?)`, c.Queue, payload, c.Due, c.Priority, c.Digest, c.Capacity, c.Duration, c.Discard, env)
	return err
}

func (c callback) payload(b job.BatchResult) ([]byte, error) {
	var value any = b
	if c.Arguments != nil {
		value = job.BatchNotification[jsontext.Value]{BatchResult: b, Arguments: c.Arguments}
	}
	return jobrun.Encode(value)
}

// SweepBatches attempts a bounded page of drained batches, one transaction
// per pair. Concurrent workers recheck eligibility under the writer lock.
func (d Dispatcher) SweepBatches(ctx context.Context, handle record.DB) (int64, error) {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return 0, poolErr
	}
	settings, checkErr := d.settings()
	if checkErr != nil {
		return 0, checkErr
	}
	size := settings.BatchSize
	n, _, err := sweepPage(ctx, db, size)
	return n, err
}

// A rejected callback pair still occupies a place on this page. Count
// selections separately so a failure cannot hide later drained batches.
func sweepPage(ctx context.Context, db *sql.DB, size int) (n int64, full bool, err error) {
	attempted := 0
	if o := observer(ctx); o != nil {
		start := time.Now()
		defer func() {
			o(context.WithoutCancel(ctx), job.Event{Kind: job.SweepStalledBatches, Count: attempted, Affected: n, Duration: time.Since(start), Err: err})
		}()
	}
	if size <= 0 {
		return 0, false, errSchedule
	}
	rows, err := db.QueryContext(ctx, "SELECT id FROM grail_jobs_batches WHERE "+drained+" ORDER BY retry_at,id LIMIT ?", size)
	if err != nil {
		return 0, false, err
	}
	defer func() { errtree.Append(&err, rows.Close()) }()
	var ids []job.BatchID
	for rows.Next() {
		var id job.BatchID
		if err := rows.Scan(&id); err != nil {
			return 0, false, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	for _, id := range ids {
		attempted++
		ok, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (bool, error) { return finish(ctx, tx, id) })
		if err != nil {
			return n, false, err
		}
		if ok {
			n++
		}
	}
	return n, len(ids) == size, nil
}

// BatchMaintenance runs alongside the member queues in job.Worker.
func (d Dispatcher) BatchMaintenance(handle record.DB) job.Poll {
	settings, err := d.settings()
	if err != nil {
		return func(context.Context) (bool, error) { return false, err }
	}
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return func(context.Context) (bool, error) { return false, poolErr }
	}
	return func(ctx context.Context) (bool, error) {
		n, full, err := sweepPage(ctx, db, settings.BatchSize)
		return n > 0 || full, err
	}
}
