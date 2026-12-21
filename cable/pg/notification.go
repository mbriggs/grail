// Package pg connects a cable hub to PostgreSQL LISTEN/NOTIFY.
package pg

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record"
)

// Listener feeds notifications into its embedded hub. Use one per database.
type Listener struct {
	Logger *slog.Logger
	ready  chan struct{}
	cable.Hub
	IdleInterval time.Duration
	mu           sync.Mutex
}

// Ready closes once, after PostgreSQL acknowledges the first LISTEN.
// It is a startup barrier. Subscriptions receive a refresh on every reconnect.
func (h *Listener) Ready() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ready == nil {
		h.ready = make(chan struct{})
	}
	return h.ready
}

func (h *Listener) connected() {
	h.Signal("")
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ready == nil {
		h.ready = make(chan struct{})
	}
	select {
	case <-h.ready:
	default:
		close(h.ready)
	}
}

// Channel is the fixed PostgreSQL notification channel. Topics travel as data.
const Channel = "grail_cable"

// Publish invalidates a topic at commit. PostgreSQL may coalesce identical
// notifications in a transaction. Never put private content in a topic.
func Publish(ctx context.Context, db record.DB, topic string) error {
	if topic == "" || len(topic) >= 8000 || !utf8.ValidString(topic) || strings.IndexByte(topic, 0) >= 0 {
		return errors.New("cable: expected a nonempty UTF-8 topic under 8000 bytes without NUL")
	}
	if db.Dialect() != arel.PostgreSQL {
		return record.ErrDialectMismatch
	}
	_, err := db.Exec(ctx, "SELECT pg_notify($1,$2)", Channel, topic)
	return err
}

// Listen owns a dedicated session until ctx is canceled. Use a direct or
// session-pooled connection. A transaction pool cannot retain LISTEN state.
func (h *Listener) Listen(ctx context.Context, config *pgx.ConnConfig) {
	logger := h.Logger
	if logger == nil {
		logger = slog.Default()
	}
	const initial = 100 * time.Millisecond
	delay := initial
	for ctx.Err() == nil {
		started := time.Now()
		err := h.listen(ctx, config)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) >= time.Minute {
			delay = initial
		}
		//nolint:gosec // Jitter spreads reconnect attempts.
		wait := delay/2 + rand.N(delay/2)
		logger.WarnContext(ctx, "cable listener disconnected", "retry_in", wait, "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		delay = min(2*delay, 30*time.Second)
	}
}

func (h *Listener) listen(ctx context.Context, config *pgx.ConnConfig) error {
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Deliver while pgx reads the message, including during an idle ping.
	// The callback only signals local channels and never uses the connection.
	dedicated := config.Copy()
	dedicated.OnNotification = func(_ *pgconn.PgConn, n *pgconn.Notification) {
		if n.Channel == Channel && n.Payload != "" {
			h.Signal(n.Payload)
		}
	}
	conn, err := pgx.ConnectConfig(setup, dedicated)
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		_ = conn.Close(closeCtx)
	}()
	if _, err := conn.Exec(setup, "LISTEN "+Channel); err != nil {
		return err
	}
	cancel()
	h.connected()
	idle := h.IdleInterval
	if idle <= 0 {
		idle = 30 * time.Second
	}
	for ctx.Err() == nil {
		wait, stop := context.WithTimeout(ctx, idle)
		err := conn.PgConn().WaitForNotification(wait)
		stop()
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			probe, done := context.WithTimeout(ctx, 5*time.Second)
			err = conn.Ping(probe)
			done()
		}
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}
