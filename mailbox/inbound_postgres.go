//go:build !grail_sqlite

package mailbox

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/mail"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

// Relay must own the commit. Releasing a caller’s savepoint cannot
// acknowledge delivery to an external sender.
type Relay struct {
	DB       *pgxpool.Pool
	Password string
	MaxBytes int64
}

func (relay Relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	serveRelay(w, r, relay.DB != nil, relay.Password, relay.MaxBytes, func(ctx context.Context, raw []byte) (bool, error) {
		return Receive(ctx, relay.DB, raw)
	})
}

// Receive claims the exact source, including any Message-ID, until purge.
func Receive(ctx context.Context, db pg.DB, raw []byte) (bool, error) {
	digest := sha256.Sum256(raw)
	return enqueue(ctx, db, `INSERT INTO grail_mailbox.inbound_emails(digest,source) VALUES($1,$2)
 ON CONFLICT (digest) DO NOTHING RETURNING id`, digest[:], raw)
}

// Retry requeues a failed receipt. A missing, purged or non-failed receipt
// returns false. A parked job instead needs job.Queue[any].Retry by failure ID.
func Retry(ctx context.Context, db pg.DB, id int64) (bool, error) {
	return enqueue(ctx, db, `UPDATE grail_mailbox.inbound_emails SET status='pending',processed_at=NULL
 WHERE id=$1 AND status='failed' RETURNING id`, id)
}

func enqueue(ctx context.Context, db pg.DB, claim string, args ...any) (bool, error) {
	return pg.Transaction(ctx, db, func(tx pgx.Tx) (bool, error) {
		var id int64
		err := tx.QueryRow(ctx, claim, args...).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if err := route.Enqueue(ctx, pg.WrapTx(tx), id); err != nil {
			return false, err
		}
		return true, nil
	})
}

func finish(ctx context.Context, tx pgx.Tx, id int64, from, to string) error {
	tag, err := tx.Exec(ctx, `UPDATE grail_mailbox.inbound_emails SET status=$3,processed_at=clock_timestamp() WHERE id=$1 AND status=$2`, id, from, to)
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("mailbox: unexpected receipt state")
	}
	return err
}

// On rejection or exhaustion the job runner has already rolled back the
// handler and its processing flag before committing the terminal status.
func terminal(status string) func(context.Context, pgx.Tx, *int64, job.Stop) error {
	return func(ctx context.Context, tx pgx.Tx, id *int64, stop job.Stop) error {
		if id == nil {
			return stop.Cause
		}
		if err := finish(ctx, tx, *id, "pending", status); err != nil {
			return err
		}
		if status == "bounced" {
			if notification, ok := errors.AsType[interface {
				error
				notification()
			}](stop.Cause); ok {
				reply, ok := notification.(*bounceReply[pgx.Tx])
				if !ok {
					return errReplyEngine
				}
				return reply.enqueue(ctx, tx)
			}
			return nil
		}
		fields := report.Fields{"receipt_id": strconv.FormatInt(*id, 10)}
		err := pg.AfterCommit(tx, func() {
			reportFailure(ctx, string(route), stop.Cause, fields)
		})
		if errors.Is(err, pg.ErrUnmanagedTransaction) {
			// A raw pgx transaction may still roll back. Report only the attempt.
			reportFailure(ctx, "grail.mailbox.attempt", stop.Cause, fields)
			return nil
		}
		return err
	}
}

func (r Router) ProcessOne(ctx context.Context, db pg.DB, handle func(context.Context, pgx.Tx, *mail.Message) error) (bool, error) {
	if handle == nil {
		return false, errors.New("mailbox: missing inbound handler")
	}
	runner := job.Runner[int64]{Queue: route, Rules: []job.Rule[int64]{
		{Match: bounceOnly, Discard: true, Handle: terminal("bounced")},
		{Name: "delivery", Match: func(error) bool { return true }, Attempts: r.Attempts, Wait: r.Wait, Handle: terminal("failed")},
	}}
	poll, pollErr := runner.HandleTx(func(ctx context.Context, tx pgx.Tx, _ int64, id int64) error {
		var raw []byte
		if err := tx.QueryRow(ctx, `UPDATE grail_mailbox.inbound_emails SET status='processing' WHERE id=$1 AND status='pending' RETURNING source`, id).Scan(&raw); err != nil {
			return err
		}
		if err := routeSource(ctx, tx, Receipt{ID: id, source: raw}, handle); err != nil {
			return err
		}
		return finish(ctx, tx, id, "processing", "delivered")
	}).Poll(db)
	if pollErr != nil {
		return false, pollErr
	}
	return poll(ctx)
}

// Purge deletes terminal receipts strictly before the cutoff. A later
// delivery of identical bytes can then create a new receipt.
func Purge(ctx context.Context, db pg.Execer, before time.Time) (int64, error) {
	tag, err := db.Exec(ctx, `DELETE FROM grail_mailbox.inbound_emails WHERE processed_at < $1`, before)
	return tag.RowsAffected(), err
}

// PurgeBatch deletes at most limit terminal receipts strictly before the
// cutoff, oldest first. Locked rows are skipped. A short page can leave
// work for a later sweep.
func PurgeBatch(ctx context.Context, db pg.Execer, before time.Time, limit int) (int64, error) {
	if limit < 1 {
		return 0, errors.New("mailbox: purge limit must be positive")
	}
	tag, err := db.Exec(ctx, purgeBatchSQL, before, limit)
	return tag.RowsAffected(), err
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
	after  pgtype.Timestamptz
	id     int64
}

// Next deletes up to limit receipts and advances past the last deletion.
// Stop on a short page. Discard the sweep if an enclosing transaction
// rolls back. Use PurgeBatch for an independent page.
func (s *Sweep) Next(ctx context.Context, db pg.DB, limit int) (int64, error) {
	if limit < 1 {
		return 0, errors.New("mailbox: purge limit must be positive")
	}
	var count, id int64
	var at pgtype.Timestamptz
	err := db.QueryRow(ctx, sweepSQL, s.Before, limit, s.after, s.id).Scan(&count, &at, &id)
	if errors.Is(err, pgx.ErrNoRows) {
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
	return &bounceReply[pgx.Tx]{enqueue: func(ctx context.Context, tx pgx.Tx) error {
		return queue.Enqueue(ctx, pg.WrapTx(tx), value)
	}}
}
