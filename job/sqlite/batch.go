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
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/job"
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
func Callback[T any](q Queue[job.BatchNotification[T]], args T, opts Options) (BatchCallback, error) {
	if !jobrun.ValidQueue(string(q)) || opts.Batch != 0 {
		return BatchCallback{}, engine.ErrSchedule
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
		return c, engine.ErrSchedule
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
func StartBatch(ctx context.Context, db sqlite.DB, opts BatchOptions, add func(*sqlite.Tx, job.BatchID) error) (job.BatchID, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (job.BatchID, error) { return start(ctx, tx, opts, add) })
}

func start(ctx context.Context, tx *sqlite.Tx, opts BatchOptions, add func(*sqlite.Tx, job.BatchID) error) (job.BatchID, error) {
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
	if _, execErr := tx.ExecContext(ctx, "UPDATE grail_jobs_batches SET started_at="+engine.NowSQL+",retry_at="+engine.NowSQL+" WHERE id=?", id); execErr != nil {
		return 0, execErr
	}
	_, err = finish(ctx, tx, id)
	return id, err
}

// The selected outcome can change when a late member joins. Check it again
// under the writer lock, even when the page reader saw a drained batch.
const (
	resolved      = "started_at IS NOT NULL AND finished_at IS NULL AND pending=0"
	needsProducer = `(coalesce(json_extract(CAST(callbacks AS TEXT),'$[2].RequireProducer'),0) OR
 coalesce(json_extract(CAST(callbacks AS TEXT),CASE WHEN failed>0 THEN '$[1].RequireProducer' ELSE '$[0].RequireProducer' END),0))`
	awaitingProducer = resolved + " AND " + needsProducer
	dueBatch         = resolved + " AND retry_at<=" + engine.NowSQL
	drained          = dueBatch + " AND NOT " + needsProducer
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
		filter = dueBatch + " AND " + needsProducer
	}
	var b job.BatchResult
	var data, env []byte
	var stamp int64
	err := tx.QueryRowContext(ctx, "UPDATE grail_jobs_batches SET finished_at="+engine.NowSQL+",callback_error='' WHERE id=? AND "+filter+" RETURNING id,description,metadata,total,total-failed,failed,finished_at,callbacks,environment", id).Scan(&b.ID, &b.Description, &b.Metadata, &b.Total, &b.Completed, &b.Failed, &stamp, &data, &env)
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
	_, err = tx.ExecContext(ctx, "UPDATE grail_jobs_batches SET finished_at=NULL,callback_error='enqueue failed',retry_at="+engine.NowSQL+"+3000 WHERE id=?", id)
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
	return sqlite.AfterCommit(tx, func() { o(context.WithoutCancel(ctx), e) })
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
 VALUES(?,?,coalesce(?,`+engine.NowSQL+`),?,?,?,?,?,?)`, c.Queue, payload, c.Due, c.Priority, c.Digest, c.Capacity, c.Duration, c.Discard, env)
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
func SweepBatches(ctx context.Context, db *sql.DB, size int) (int64, error) {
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
		return 0, false, engine.ErrSchedule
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
func BatchMaintenance(db *sql.DB) job.Poll {
	return func(ctx context.Context) (bool, error) {
		n, full, err := sweepPage(ctx, db, job.DefaultBatchSize)
		return n > 0 || full, err
	}
}

// BatchStatus reads the logical counts, including resolved discards.
func BatchStatus(ctx context.Context, db sqlite.DB, id job.BatchID) (status job.BatchStatus, failure error) {
	var b job.BatchStatus
	rows, err := db.QueryContext(ctx, "SELECT id,description,metadata,total,pending,total-pending-failed,failed,started_at,finished_at,callback_error,"+awaitingProducer+" FROM grail_jobs_batches WHERE id=?", id)
	if err != nil {
		return b, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	if !rows.Next() {
		if rowsErr := rows.Err(); rowsErr != nil {
			return b, rowsErr
		}
		return b, sql.ErrNoRows
	}
	var start, end *int64
	err = rows.Scan(&b.ID, &b.Description, &b.Metadata, &b.Total, &b.Pending, &b.Completed, &b.Failed, &start, &end, &b.CallbackError, &b.AwaitingProducer)
	b.StartedAt, b.FinishedAt = batchTime(start), batchTime(end)
	if err == nil {
		err = jobrun.CheckCounts(b.Total, b.Pending, b.Completed, b.Failed)
	}
	return b, err
}

func batchTime(ms *int64) *time.Time {
	if ms == nil {
		return nil
	}
	t := time.UnixMilli(*ms).UTC()
	return &t
}

// ClearBatches removes successful history. Callback payloads are independent.
func ClearBatches(ctx context.Context, db sqlite.Execer, before time.Time, size int) (int64, error) {
	if before.IsZero() || size <= 0 {
		return 0, engine.ErrSchedule
	}
	res, err := db.ExecContext(ctx, "DELETE FROM grail_jobs_batches WHERE id IN (SELECT id FROM grail_jobs_batches WHERE failed=0 AND finished_at<? ORDER BY finished_at,id LIMIT ?)", before.UnixMilli(), size)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Batches pages through history newest first without exposing application data.
// Pass zero to start, then the last ID received to continue.
func Batches(ctx context.Context, db sqlite.DB, before job.BatchID, size int) (summaries []job.BatchSummary, failure error) {
	if before < 0 || size <= 0 {
		return nil, engine.ErrSchedule
	}
	rows, err := db.QueryContext(ctx, `SELECT id,total,pending,total-pending-failed,failed,finished_at,callback_error,`+awaitingProducer+`
 FROM grail_jobs_batches WHERE id<=coalesce(nullif(?,0)-1,9223372036854775807) ORDER BY id DESC LIMIT ?`, before, size)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	page := []job.BatchSummary{}
	for rows.Next() {
		var b job.BatchSummary
		var end *int64
		if err := rows.Scan(&b.ID, &b.Total, &b.Pending, &b.Completed, &b.Failed, &end, &b.CallbackError, &b.AwaitingProducer); err != nil {
			return nil, err
		}
		b.FinishedAt = batchTime(end)
		page = append(page, b)
	}
	return page, rows.Err()
}
