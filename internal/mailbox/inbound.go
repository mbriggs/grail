// Package mailbox trials asynchronous inbound mail using transactional jobs.
package mailbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/internal/jobrun"
	"grail/job"
	"grail/record"
	"grail/web"
)

const Schema = `CREATE TABLE inbound_emails (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 digest bytea NOT NULL UNIQUE,
 source bytea NOT NULL,
 status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','processing','delivered','bounced','failed')),
 processed_at timestamptz,
 CHECK ((processed_at IS NULL) = (status IN ('pending','processing')))
)`

const route job.Queue[int64] = "grail.mailbox.route"

// Relay must own the commit. Releasing a caller’s savepoint cannot
// acknowledge delivery to an external sender.
type Relay struct {
	DB       *pgxpool.Pool
	Password string
	MaxBytes int64
}

func (relay Relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if relay.DB == nil || relay.Password == "" || relay.MaxBytes <= 0 || !web.IsHTTPS(r) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	user, password, ok := r.BasicAuth()
	if !ok || user != "actionmailbox" || subtle.ConstantTimeCompare([]byte(password), []byte(relay.Password)) != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="Action Mailbox"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "message/rfc822" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, relay.MaxBytes))
	var large *http.MaxBytesError
	switch {
	case errors.As(err, &large):
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	case err != nil || len(raw) == 0:
		w.WriteHeader(http.StatusBadRequest)
	default:
		if _, err := Receive(r.Context(), relay.DB, raw); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// Receive claims the exact source, including any Message-ID, until purge.
func Receive(ctx context.Context, db record.DB, raw []byte) (bool, error) {
	digest := sha256.Sum256(raw)
	return record.Transaction(ctx, db, func(tx pgx.Tx) (bool, error) {
		var id int64
		err := tx.QueryRow(ctx, `INSERT INTO inbound_emails(digest,source) VALUES($1,$2) ON CONFLICT (digest) DO NOTHING RETURNING id`, digest[:], raw).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if err := route.Enqueue(ctx, tx, id); err != nil {
			return false, err
		}
		return true, nil
	})
}

var ErrBounce = errors.New("mailbox: unroutable message")

func finish(ctx context.Context, tx pgx.Tx, id int64, from, to string) error {
	tag, err := tx.Exec(ctx, `UPDATE inbound_emails SET status=$3,processed_at=clock_timestamp() WHERE id=$1 AND status=$2`, id, from, to)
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
		return finish(ctx, tx, *id, "pending", status)
	}
}

// A bounce only settles a delivery when no other failure needs a retry.
func bounceOnly(err error) bool {
	return jobrun.SingleCause(err, func(cause error) bool { return cause == ErrBounce })
}

// Router uses job.Rule defaults for attempts and delay. The receipt owns
// the terminal transitions, including immediate rejection on ErrBounce.
type Router struct {
	Attempts int
	Wait     job.Delay
}

func (r Router) ProcessOne(ctx context.Context, db record.DB, handle func(context.Context, pgx.Tx, *mail.Message) error) (bool, error) {
	if handle == nil {
		return false, errors.New("mailbox: missing inbound handler")
	}
	runner := job.Runner[int64]{Queue: route, Rules: []job.Rule[int64]{
		{Match: bounceOnly, Discard: true, Handle: terminal("bounced")},
		{Name: "delivery", Match: func(error) bool { return true }, Attempts: r.Attempts, Wait: r.Wait, Handle: terminal("failed")},
	}}
	return runner.WorkOneTx(ctx, db, func(ctx context.Context, tx pgx.Tx, _ int64, id int64) error {
		var raw []byte
		if err := tx.QueryRow(ctx, `UPDATE inbound_emails SET status='processing' WHERE id=$1 AND status='pending' RETURNING source`, id).Scan(&raw); err != nil {
			return err
		}
		msg, err := mail.ReadMessage(bytes.NewReader(raw))
		if err != nil {
			return ErrBounce
		}
		if err := handle(ctx, tx, msg); err != nil {
			return err
		}
		return finish(ctx, tx, id, "processing", "delivered")
	})
}

func Purge(ctx context.Context, db record.Execer, before time.Time) (int64, error) {
	tag, err := db.Exec(ctx, `DELETE FROM inbound_emails WHERE processed_at < $1`, before)
	return tag.RowsAffected(), err
}
