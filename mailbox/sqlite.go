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

	"github.com/mbriggs/grail/job"
	sqlitejob "github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

const sqliteRoute = sqlitejob.Queue[int64](route)

// SQLiteRelay accepts the Action Mailbox relay protocol. Like Relay it
// acknowledges only after committing the source and its routing job.
type SQLiteRelay struct {
	DB       *sql.DB
	Password string
	MaxBytes int64
}

func (relay SQLiteRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	serveRelay(w, r, relay.DB != nil, relay.Password, relay.MaxBytes, func(ctx context.Context, raw []byte) (bool, error) {
		return ReceiveSQLite(ctx, relay.DB, raw)
	})
}

// ReceiveSQLite returns false for an exact duplicate retained in the mailbox.
func ReceiveSQLite(ctx context.Context, db *sql.DB, raw []byte) (bool, error) {
	digest := sha256.Sum256(raw)
	return enqueueSQLite(ctx, db, `INSERT INTO grail_mailbox_inbound_emails(digest,source) VALUES(?,?)
 ON CONFLICT(digest) DO NOTHING RETURNING id`, digest[:], raw)
}

// RetrySQLite requeues a failed receipt once. Parked jobs need a job retry instead.
func RetrySQLite(ctx context.Context, db *sql.DB, id int64) (bool, error) {
	return enqueueSQLite(ctx, db, `UPDATE grail_mailbox_inbound_emails SET status='pending',processed_at=NULL
 WHERE id=? AND status='failed' RETURNING id`, id)
}

func enqueueSQLite(ctx context.Context, db *sql.DB, claim string, args ...any) (bool, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (bool, error) {
		var id int64
		err := tx.QueryRowContext(ctx, claim, args...).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if err := sqliteRoute.Enqueue(ctx, tx, id); err != nil {
			return false, err
		}
		return true, nil
	})
}

// BounceWithSQLite requests a notification committed with the bounce.
// Use it as the return value of a ProcessOneSQLite handler.
func BounceWithSQLite[T any](queue sqlitejob.Queue[T], value T) error {
	if queue == "" || string(queue) == string(route) {
		return errors.New("mailbox: invalid notification queue")
	}
	return &bounceReply[*sqlite.Tx]{enqueue: func(ctx context.Context, tx *sqlite.Tx) error { return queue.Enqueue(ctx, tx, value) }}
}

func finishSQLite(ctx context.Context, tx *sqlite.Tx, id int64, from, to string) error {
	var done int64
	return tx.QueryRowContext(ctx, `UPDATE grail_mailbox_inbound_emails SET status=?,processed_at=?
 WHERE id=? AND status=? RETURNING id`, to, time.Now().UnixMilli(), id, from).Scan(&done)
}

func terminalSQLite(status string) func(context.Context, *sqlite.Tx, *int64, job.Stop) error {
	return func(ctx context.Context, tx *sqlite.Tx, id *int64, stop job.Stop) error {
		if id == nil {
			return stop.Cause
		}
		if err := finishSQLite(ctx, tx, *id, "pending", status); err != nil {
			return err
		}
		if status == "bounced" {
			if notification, ok := errors.AsType[interface {
				error
				notification()
			}](stop.Cause); ok {
				reply, ok := notification.(*bounceReply[*sqlite.Tx])
				if !ok {
					return errReplyEngine
				}
				return reply.enqueue(ctx, tx)
			}
			return nil
		}
		fields := report.Fields{"receipt_id": strconv.FormatInt(*id, 10)}
		return sqlite.AfterCommit(tx, func() { reportFailure(ctx, string(route), stop.Cause, fields) })
	}
}

// ProcessOneSQLite handles at most one receipt. The handler's SQL effects,
// delivered status and job acknowledgment share a writer transaction.
func (r Router) ProcessOneSQLite(ctx context.Context, db *sql.DB, handle func(context.Context, *sqlite.Tx, *mail.Message) error) (bool, error) {
	if handle == nil {
		return false, errors.New("mailbox: missing inbound handler")
	}
	runner := sqlitejob.Runner[int64]{Queue: sqliteRoute, Rules: []sqlitejob.Rule[int64]{
		{Match: bounceOnly, Discard: true, Handle: terminalSQLite("bounced")},
		{Name: "delivery", Match: func(error) bool { return true }, Attempts: r.Attempts, Wait: r.Wait, Handle: terminalSQLite("failed")},
	}}
	poll := runner.PollTx(db, func(ctx context.Context, tx *sqlite.Tx, _ int64, id int64) error {
		var raw []byte
		if err := tx.QueryRowContext(ctx, `UPDATE grail_mailbox_inbound_emails SET status='processing' WHERE id=? AND status='pending' RETURNING source`, id).Scan(&raw); err != nil {
			return err
		}
		if err := routeSource(ctx, tx, Receipt{ID: id, source: raw}, handle); err != nil {
			return err
		}
		return finishSQLite(ctx, tx, id, "processing", "delivered")
	})
	if poll == nil {
		return false, errors.New("mailbox: invalid SQLite router configuration")
	}
	return poll(ctx)
}

// PurgeBatchSQLite removes up to limit terminal receipts strictly before
// the cutoff, oldest first. Each page takes the SQLite writer once.
func PurgeBatchSQLite(ctx context.Context, db sqlite.Execer, before time.Time, limit int) (int64, error) {
	if limit < 1 {
		return 0, errors.New("mailbox: purge limit must be positive")
	}
	// Stored milliseconds are eligible even one nanosecond past a tick.
	cutoff := before.UnixMilli()
	if before.Nanosecond()%int(time.Millisecond) != 0 {
		cutoff++
	}
	result, err := db.ExecContext(ctx, `DELETE FROM grail_mailbox_inbound_emails WHERE id IN (
 SELECT id FROM grail_mailbox_inbound_emails WHERE processed_at < ? ORDER BY processed_at,id LIMIT ?)`, cutoff, limit)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
