//go:build !grail_sqlite

package cable

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

// Postgres stores broadcasts in a PostgreSQL database or transaction.
// A transactional broadcast commits alongside the application write.
type Postgres struct{ DB record.DB }

// Broadcast serializes writers on a topic row until commit. A global sequence
// alone could let a later commit skip a lower outstanding position.
func (p Postgres) Broadcast(ctx context.Context, topic string, payload []byte) (int64, error) {
	if err := validateTopic(topic); err != nil {
		return 0, err
	}
	var position int64
	if p.DB.Dialect() != arel.PostgreSQL {
		return 0, record.ErrDialectMismatch
	}
	err := record.ScanRow(ctx, p.DB, "SELECT grail_cable.broadcast($1,$2)", []any{topic, payload}, &position)
	return position, err
}

func (p Postgres) Head(ctx context.Context, topic string) (int64, error) {
	if err := validateTopic(topic); err != nil {
		return 0, err
	}
	var pos int64
	if p.DB.Dialect() != arel.PostgreSQL {
		return 0, record.ErrDialectMismatch
	}
	err := record.ScanRow(ctx, p.DB, "SELECT coalesce((SELECT position FROM grail_cable.topics WHERE topic=$1),0)", []any{topic}, &pos)
	return pos, err
}

func (p Postgres) Read(ctx context.Context, topic string, after int64, limit int) (_ []Message, failure error) {
	if err := validateRead(topic, after, limit); err != nil {
		return nil, err
	}
	if p.DB.Dialect() != arel.PostgreSQL {
		return nil, record.ErrDialectMismatch
	}
	rows, err := p.DB.Query(ctx, `SELECT h.position,m.position,m.payload
 FROM (SELECT coalesce((SELECT position FROM grail_cable.topics WHERE topic=$1),0) AS position) h
 LEFT JOIN (SELECT position,payload FROM grail_cable.messages
 WHERE topic=$1 AND position>$2 ORDER BY position LIMIT $3) m ON true
 ORDER BY m.position`, topic, after, limit)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	return collect(rows, after, limit)
}

// Trim removes a bounded batch while preserving topic positions.
func (p Postgres) Trim(ctx context.Context, before time.Time, limit int) (int64, error) {
	cutoff := trimCutoff(before, time.Microsecond)
	return p.trim(ctx, &cutoff, 0, limit)
}

// TrimOlderThan measures retention using the database clock.
func (p Postgres) TrimOlderThan(ctx context.Context, age time.Duration, limit int) (int64, error) {
	if age <= 0 {
		return 0, errors.New("cable: expected positive retention")
	}
	return p.trim(ctx, nil, age, limit)
}

func (p Postgres) trim(ctx context.Context, before *time.Time, age time.Duration, limit int) (int64, error) {
	if limit < 1 {
		return 0, errors.New("cable: invalid trim batch")
	}
	if p.DB.Dialect() != arel.PostgreSQL {
		return 0, record.ErrDialectMismatch
	}
	return p.DB.Exec(ctx, `WITH victims AS (
 SELECT topic,position FROM grail_cable.messages
 WHERE created_at < coalesce($1::timestamptz,statement_timestamp()-$3::interval)
 ORDER BY created_at,topic,position LIMIT $2 FOR UPDATE SKIP LOCKED)
 DELETE FROM grail_cable.messages m USING victims v
 WHERE m.topic=v.topic AND m.position=v.position`, before, limit, pgtype.Interval{Microseconds: age.Microseconds(), Valid: true})
}

// BroadcastBatch reserves a consecutive range on each topic. The sorted
// upsert takes topic locks in the same order for overlapping batches.
func (p Postgres) BroadcastBatch(ctx context.Context, batch []Broadcast) error {
	if len(batch) == 0 {
		return nil
	}
	topics := make([]string, len(batch))
	data := make([][]byte, len(batch))
	for i, b := range batch {
		if err := validateTopic(b.Topic); err != nil {
			return err
		}
		topics[i], data[i] = b.Topic, b.Payload
		if data[i] == nil {
			data[i] = []byte{}
		}
	}
	if p.DB.Dialect() != arel.PostgreSQL {
		return record.ErrDialectMismatch
	}
	_, err := p.DB.Exec(ctx, `WITH input AS (
 SELECT name COLLATE "C" AS topic,body,ord FROM unnest($1::text[],$2::bytea[]) WITH ORDINALITY AS i(name,body,ord)
 ), heads AS (
 INSERT INTO grail_cable.topics AS t(topic,position)
 SELECT topic,count(*) FROM input GROUP BY topic ORDER BY topic
 ON CONFLICT(topic) DO UPDATE SET position=t.position+excluded.position
 RETURNING topic,position
 ), stamp AS (
 -- Sample once after all topic locks are held. A statement can start
 -- before the preceding publisher acquires its position.
 SELECT clock_timestamp() AS created_at FROM heads HAVING count(*) > 0
 ), appended AS (
 INSERT INTO grail_cable.messages(topic,position,payload,created_at)
 SELECT topic,position-row_number() OVER (PARTITION BY topic ORDER BY ord DESC)+1,body,created_at
 FROM input JOIN heads USING(topic) CROSS JOIN stamp ORDER BY ord RETURNING topic
 ) SELECT pg_notify($3,topic) FROM appended GROUP BY topic`, topics, data, Channel)
	return err
}

// Keep each cursor's index seek and limit independent of busy neighbors.
func (p Postgres) readMany(ctx context.Context, cursors []cursor, limit int) (_ []readResult, failure error) {
	topics := make([]string, len(cursors))
	positions := make([]int64, len(cursors))
	for i, c := range cursors {
		topics[i], positions[i] = c.topic, c.after
	}
	if p.DB.Dialect() != arel.PostgreSQL {
		return nil, record.ErrDialectMismatch
	}
	rows, err := p.DB.Query(ctx, `SELECT i.ord-1,coalesce(t.position,0),m.position,m.payload
 FROM unnest($1::text[],$2::bigint[]) WITH ORDINALITY AS i(topic,pos,ord)
 LEFT JOIN grail_cable.topics t ON t.topic=i.topic COLLATE "C"
 LEFT JOIN LATERAL (SELECT position,payload FROM grail_cable.messages
 WHERE topic=i.topic COLLATE "C" AND position>i.pos ORDER BY position LIMIT $3) m ON true
 ORDER BY i.ord,m.position`, topics, positions, limit)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	return collectMany(rows, cursors, limit)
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

func (p Postgres) Encrypted(e Encryption) EncryptedLog { return EncryptedLog{p, e} }

func postgresReader(source any) batchReader {
	switch db := source.(type) {
	case Postgres:
		return db
	case *Postgres:
		return db
	}
	return nil
}
