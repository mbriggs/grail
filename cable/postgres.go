// Package cable provides coalesced PostgreSQL invalidations and ordered,
// retained message streams backed by PostgreSQL or SQLite.
package cable

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Channel is the fixed PostgreSQL notification channel. Topics travel as data.
const Channel = "grail_cable"

type Execer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// Publish invalidates a topic at commit. PostgreSQL may coalesce identical
// notifications in a transaction. Never put private content in a topic.
func Publish(ctx context.Context, db Execer, topic string) error {
	if topic == "" || len(topic) >= 8000 || !utf8.ValidString(topic) || strings.IndexByte(topic, 0) >= 0 {
		return errors.New("cable: expected a nonempty UTF-8 topic under 8000 bytes without NUL")
	}
	_, err := db.Exec(ctx, "SELECT pg_notify($1,$2)", Channel, topic)
	return err
}

// Hub fans out refresh signals. Configure before starting a listener.
// The zero value checks idle connections every 30 seconds.
type Hub struct {
	IdleInterval time.Duration
	Logger       *slog.Logger
	ready        chan struct{}

	mu     sync.Mutex
	topics map[string]map[hubTarget]struct{}
}

// Each target is either a direct subscriber or an existing shared poll.
type hubTarget struct {
	ch   chan struct{}
	poll *poll
}

// Subscribe returns a buffered signal and a function to stop receiving it.
func (h *Hub) Subscribe(topics ...string) (<-chan struct{}, func()) {
	topics = slices.Clone(topics)
	target := hubTarget{ch: make(chan struct{}, 1)}
	h.add(target, topics...)
	return target.ch, func() { h.remove(target, topics...) }
}

func (h *Hub) add(target hubTarget, topics ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.topics == nil {
		h.topics = make(map[string]map[hubTarget]struct{})
	}
	for _, topic := range topics {
		if h.topics[topic] == nil {
			h.topics[topic] = make(map[hubTarget]struct{})
		}
		h.topics[topic][target] = struct{}{}
	}
}

func (h *Hub) remove(target hubTarget, topics ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, topic := range topics {
		delete(h.topics[topic], target)
		if len(h.topics[topic]) == 0 {
			delete(h.topics, topic)
		}
	}
}

// An empty topic refreshes every subscription after a listener reconnect.
func (h *Hub) signal(topic string) {
	pending := make([]*poll, 0, 8)
	wake := func(subs map[hubTarget]struct{}) {
		for target := range subs {
			if target.poll != nil {
				pending = append(pending, target.poll)
				continue
			}
			select {
			case target.ch <- struct{}{}:
			default:
			}
		}
	}
	h.mu.Lock()
	if topic != "" {
		wake(h.topics[topic])
	} else {
		// A waiting receiver can consume a refresh between two sends.
		// Visit each subscription once even when it spans several topics.
		all := make(map[hubTarget]struct{})
		for _, subs := range h.topics {
			maps.Copy(all, subs)
		}
		wake(all)
	}
	h.mu.Unlock()

	// Registration holds Listener.mu before Hub.mu. Release Hub.mu
	// before taking any listener lock, then check the poll is still live.
	for _, p := range pending {
		p.listener.notify(p)
	}
}

// Ready closes once, after PostgreSQL acknowledges the first LISTEN.
// It is a startup barrier. Subscriptions receive a refresh on every reconnect.
func (h *Hub) Ready() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ready == nil {
		h.ready = make(chan struct{})
	}
	return h.ready
}

func (h *Hub) connected() {
	h.signal("")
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

// Listen owns a dedicated session until ctx is canceled. Use a direct or
// session-pooled connection. A transaction pool cannot retain LISTEN state.
func (h *Hub) Listen(ctx context.Context, config *pgx.ConnConfig) {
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

func (h *Hub) listen(ctx context.Context, config *pgx.ConnConfig) error {
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Deliver while pgx reads the message, including during an idle ping.
	// The callback only signals local channels and never uses the connection.
	dedicated := config.Copy()
	dedicated.OnNotification = func(_ *pgconn.PgConn, n *pgconn.Notification) {
		if n.Channel == Channel && n.Payload != "" {
			h.signal(n.Payload)
		}
	}
	conn, err := pgx.ConnectConfig(setup, dedicated)
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		conn.Close(closeCtx)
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
