package mailbox

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"net/mail"
	"strconv"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

// Relay must own the commit. Releasing a caller’s savepoint cannot
// acknowledge delivery to an external sender.
type Relay struct {
	DB       record.DB
	Password string
	MaxBytes int64
}

func (relay Relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	serveRelay(w, r, relay.DB != nil && relay.DB.Callbacks().Idle(), relay.Password, relay.MaxBytes, func(ctx context.Context, raw []byte) (bool, error) {
		return Receive(ctx, relay.DB, raw)
	})
}

// Receive claims an exact source until its receipt is purged. The routing
// job is committed atomically with the original source.
func Receive(ctx context.Context, db record.DB, raw []byte) (bool, error) {
	digest := sha256.Sum256(raw)
	claim := `INSERT INTO grail_mailbox.inbound_emails(digest,source) VALUES($1,$2)
 ON CONFLICT (digest) DO NOTHING RETURNING id`
	if db.Dialect() == arel.SQLite {
		claim = `INSERT INTO grail_mailbox_inbound_emails(digest,source) VALUES(?,?)
 ON CONFLICT(digest) DO NOTHING RETURNING id`
	}
	return enqueue(ctx, db, claim, digest[:], raw)
}

// Retry requeues a failed receipt once. A parked job needs a job retry instead.
func Retry(ctx context.Context, db record.DB, id int64) (bool, error) {
	claim := `UPDATE grail_mailbox.inbound_emails SET status='pending',processed_at=NULL
 WHERE id=$1 AND status='failed' RETURNING id`
	if db.Dialect() == arel.SQLite {
		claim = `UPDATE grail_mailbox_inbound_emails SET status='pending',processed_at=NULL
 WHERE id=? AND status='failed' RETURNING id`
	}
	return enqueue(ctx, db, claim, id)
}

func enqueue(ctx context.Context, db record.DB, claim string, args ...any) (bool, error) {
	return record.Transaction(ctx, db, func(tx record.Tx) (bool, error) {
		var id int64
		err := record.ScanRow(ctx, tx, claim, args, &id)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		err = route.Enqueue(ctx, tx, id)
		return err == nil, err
	})
}

func finish(ctx context.Context, tx record.Tx, id int64, from, to string) error {
	var n int64
	var err error
	if tx.Dialect() == arel.SQLite {
		n, err = tx.Exec(ctx, `UPDATE grail_mailbox_inbound_emails SET status=?,processed_at=? WHERE id=? AND status=?`, to, time.Now().UnixMilli(), id, from)
	} else {
		n, err = tx.Exec(ctx, `UPDATE grail_mailbox.inbound_emails SET status=$3,processed_at=clock_timestamp() WHERE id=$1 AND status=$2`, id, from, to)
	}
	if err == nil && n != 1 {
		return errors.New("mailbox: unexpected receipt state")
	}
	return err
}

// On rejection or exhaustion the job runner has already rolled back the
// handler and its processing flag before committing the terminal status.
func terminal(status string) func(context.Context, record.Tx, *int64, job.Stop) error {
	return func(ctx context.Context, tx record.Tx, id *int64, stop job.Stop) error {
		if id == nil {
			return stop.Cause
		}
		if err := finish(ctx, tx, *id, "pending", status); err != nil {
			return err
		}
		if status == "bounced" {
			if reply, ok := errors.AsType[*bounceReply](stop.Cause); ok {
				return reply.enqueue(ctx, tx)
			}
			return nil
		}
		fields := report.Fields{"receipt_id": strconv.FormatInt(*id, 10)}
		err := tx.AfterCommit(func() {
			reportFailure(ctx, string(route), stop.Cause, fields)
		})
		if errors.Is(err, record.ErrUnmanagedTransaction) {
			// A raw pgx transaction may still roll back. Report only the attempt.
			reportFailure(ctx, "grail.mailbox.attempt", stop.Cause, fields)
			return nil
		}
		return err
	}
}

// abandon fails a receipt whose job stopped without a rule, as when its worker died each
// time. Otherwise it would stay pending with nothing left to deliver it.
func abandon(ctx context.Context, tx record.Tx, id *int64, stop job.Stop) error {
	if id == nil {
		return nil
	}
	query := "SELECT status='pending' FROM grail_mailbox.inbound_emails WHERE id=$1"
	if tx.Dialect() == arel.SQLite {
		query = "SELECT status='pending' FROM grail_mailbox_inbound_emails WHERE id=?"
	}
	var pending bool
	if err := record.ScanRow(ctx, tx, query, []any{*id}, &pending); err != nil || !pending {
		return err
	}
	if err := terminal("failed")(ctx, tx, id, stop); err != nil {
		return err
	}
	stop.Settle() // Retry makes a job of its own.
	return nil
}

// Poll binds the retry policy and handler once for a worker. SQL effects,
// delivered status and job acknowledgement share a transaction.
func (r Router) Poll(db record.DB, handle func(context.Context, record.Tx, *mail.Message) error) (job.Poll, error) {
	if handle == nil {
		return nil, errors.New("mailbox: missing inbound handler")
	}
	if db == nil {
		return nil, errors.New("mailbox: missing database")
	}
	claim := `UPDATE grail_mailbox.inbound_emails SET status='processing' WHERE id=$1 AND status='pending' RETURNING source`
	if db.Dialect() == arel.SQLite {
		claim = `UPDATE grail_mailbox_inbound_emails SET status='processing' WHERE id=? AND status='pending' RETURNING source`
	}
	process := func(ctx context.Context, tx record.Tx, _ int64, id int64) error {
		var raw []byte
		if err := record.ScanRow(ctx, tx, claim, []any{id}, &raw); err != nil {
			return err
		}
		if err := routeSource(ctx, tx, Receipt{ID: id, source: raw}, handle); err != nil {
			return err
		}
		return finish(ctx, tx, id, "processing", "delivered")
	}
	runner := job.Runner[int64]{Queue: route, OnStop: abandon, Rules: []job.Rule[int64]{
		{Match: bounceOnly, Discard: true, Handle: terminal("bounced")},
		{Name: "delivery", Match: func(error) bool { return true }, Attempts: r.Attempts, Wait: r.Wait, Handle: terminal("failed")},
	}}
	return runner.HandleTx(process).Poll(db)
}

// ProcessOne handles at most one receipt. Use Poll in a worker loop.
func (r Router) ProcessOne(ctx context.Context, db record.DB, handle func(context.Context, record.Tx, *mail.Message) error) (bool, error) {
	poll, err := r.Poll(db, handle)
	if err != nil {
		return false, err
	}
	return poll(ctx)
}

func cutoffMillis(before time.Time) int64 {
	// Stored milliseconds are eligible even one nanosecond past a tick.
	cutoff := before.UnixMilli()
	if before.Nanosecond()%int(time.Millisecond) != 0 {
		cutoff++
	}
	return cutoff
}

// Purge deletes terminal receipts strictly before the cutoff.
func Purge(ctx context.Context, db record.DB, before time.Time) (int64, error) {
	if db.Dialect() == arel.SQLite {
		return db.Exec(ctx, `DELETE FROM grail_mailbox_inbound_emails WHERE processed_at < ?`, cutoffMillis(before))
	}
	return db.Exec(ctx, `DELETE FROM grail_mailbox.inbound_emails WHERE processed_at < $1`, before)
}

// PurgeBatch deletes at most limit terminal receipts strictly before the
// cutoff. PostgreSQL skips locked rows. Revisit these in a later sweep.
func PurgeBatch(ctx context.Context, db record.DB, before time.Time, limit int) (int64, error) {
	if limit < 1 {
		return 0, errors.New("mailbox: purge limit must be positive")
	}
	if db.Dialect() == arel.SQLite {
		return db.Exec(ctx, `DELETE FROM grail_mailbox_inbound_emails WHERE id IN (
 SELECT id FROM grail_mailbox_inbound_emails WHERE processed_at < ? ORDER BY processed_at,id LIMIT ?)`, cutoffMillis(before), limit)
	}
	return db.Exec(ctx, purgeBatchSQL, before, limit)
}

// Collect a bounded array of locked keys so a generic plan can use the
// primary key for deletion even when most of the table is expired.
const purgeStart = `DELETE FROM grail_mailbox.inbound_emails WHERE id = ANY(ARRAY(
 SELECT id FROM grail_mailbox.inbound_emails WHERE processed_at < $1`
const purgeEnd = ` ORDER BY processed_at, id LIMIT $2 FOR UPDATE SKIP LOCKED))`
const purgeBatchSQL = purgeStart + purgeEnd

// Sweep walks terminal receipts strictly before Before. Use one Sweep
// per serial pass. A new pass revisits earlier locks and late arrivals.
type Sweep struct {
	Before time.Time
	after  *time.Time
	id     int64
}

// Next deletes up to limit receipts and advances past the last deletion.
// Stop on a short page. Discard the sweep if an enclosing transaction
// rolls back. Use PurgeBatch for an independent page.
func (s *Sweep) Next(ctx context.Context, db record.DB, limit int) (int64, error) {
	if limit < 1 {
		return 0, errors.New("mailbox: purge limit must be positive")
	}
	if db.Dialect() == arel.SQLite {
		return PurgeBatch(ctx, db, s.Before, limit)
	}
	var count, id int64
	var at *time.Time
	err := record.ScanRow(ctx, db, sweepSQL, []any{s.Before, limit, s.after, s.id}, &count, &at, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	s.after, s.id = at, id
	return count, nil
}

// DELETE does not guarantee RETURNING order. Sort only the deleted page.
const sweepSQL = `WITH removed AS (` + purgeStart + `
 AND (processed_at,id) > (COALESCE($3::timestamptz,'-infinity'),$4)` + purgeEnd + `
 RETURNING processed_at,id)
 SELECT count(*) OVER (),processed_at,id FROM removed ORDER BY processed_at DESC,id DESC LIMIT 1`

// BounceWith rejects a message and requests one transactional notification.
// Return this error from a Router handler. Pass durable identifiers so the
// worker can authorize its recipient independently of the incoming headers.
// Automatic messages and delivery reports bounce without a notification.
func BounceWith[T any](queue job.Queue[T], value T) error {
	if queue == "" || string(queue) == string(route) {
		return errors.New("mailbox: invalid notification queue")
	}
	return &bounceReply{enqueue: func(ctx context.Context, tx record.Tx) error { return queue.Enqueue(ctx, tx, value) }}
}
