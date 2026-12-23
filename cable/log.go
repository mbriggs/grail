package cable

import (
	"context"
	"errors"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

// Log retains ordered broadcasts in a database or transaction. A managed
// transaction signals Hub only after the outer commit. Other processes
// discover changes by polling or through a PostgreSQL notification listener.
type Log struct {
	DB  record.DB
	Hub *Hub
}

func (p Log) afterCommit(f func()) error {
	err := p.DB.Callbacks().AfterCommit(f)
	// A borrowed native transaction or connection may still roll back.
	// Polling readers will discover its messages after the owner commits.
	if errors.Is(err, record.ErrUnmanagedTransaction) {
		return nil
	}
	return err
}

// Broadcast appends a message, returning its position within the topic.
func (p Log) Broadcast(ctx context.Context, topic string, payload []byte) (int64, error) {
	if err := validateTopic(topic); err != nil {
		return 0, err
	}
	var query string
	switch p.DB.Dialect() {
	case arel.PostgreSQL:
		query = "SELECT grail_cable.broadcast($1,$2)"
	case arel.SQLite:
		query = `INSERT INTO grail_cable_messages(topic,position,payload)
 VALUES(?1,coalesce((SELECT position FROM grail_cable_topics WHERE topic=?1),0)+1,?2)
 RETURNING position`
	default:
		return 0, record.ErrDialectMismatch
	}
	if payload == nil {
		payload = []byte{}
	}
	var position int64
	err := record.ScanRow(ctx, p.DB, query, []any{topic, payload}, &position)
	if err == nil && p.Hub != nil {
		err = p.afterCommit(func() { p.Hub.Signal(topic) })
	}
	return position, err
}

func (p Log) Head(ctx context.Context, topic string) (int64, error) {
	if err := validateTopic(topic); err != nil {
		return 0, err
	}
	var query string
	switch p.DB.Dialect() {
	case arel.PostgreSQL:
		query = "SELECT coalesce((SELECT position FROM grail_cable.topics WHERE topic=$1),0)"
	case arel.SQLite:
		query = "SELECT coalesce((SELECT position FROM grail_cable_topics WHERE topic=?),0)"
	default:
		return 0, record.ErrDialectMismatch
	}
	var pos int64
	err := record.ScanRow(ctx, p.DB, query, []any{topic}, &pos)
	return pos, err
}

func (p Log) Read(ctx context.Context, topic string, after int64, limit int) (_ []Message, failure error) {
	if err := validateRead(topic, after, limit); err != nil {
		return nil, err
	}
	var query string
	switch p.DB.Dialect() {
	case arel.PostgreSQL:
		query = `SELECT h.position,m.position,m.payload
 FROM (SELECT coalesce((SELECT position FROM grail_cable.topics WHERE topic=$1),0) AS position) h
 LEFT JOIN (SELECT position,payload FROM grail_cable.messages
 WHERE topic=$1 AND position>$2 ORDER BY position LIMIT $3) m ON true
 ORDER BY m.position`
	case arel.SQLite:
		query = `SELECT h.position,m.position,m.payload
 FROM (SELECT coalesce((SELECT position FROM grail_cable_topics WHERE topic=?1),0) AS position) h
 LEFT JOIN (SELECT position,payload FROM grail_cable_messages
 WHERE topic=?1 AND position>?2 ORDER BY position LIMIT ?3) m ON true
 ORDER BY m.position`
	default:
		return nil, record.ErrDialectMismatch
	}
	rows, err := p.DB.Query(ctx, query, topic, after, limit)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	return collect(rows, after, limit)
}

// Trim removes a bounded batch while preserving topic positions.
func (p Log) Trim(ctx context.Context, before time.Time, limit int) (int64, error) {
	return p.trim(ctx, &before, 0, limit)
}

// TrimOlderThan measures retention using the database clock.
func (p Log) TrimOlderThan(ctx context.Context, age time.Duration, limit int) (int64, error) {
	if age <= 0 {
		return 0, errors.New("cable: expected positive retention")
	}
	return p.trim(ctx, nil, age, limit)
}

func (p Log) trim(ctx context.Context, before *time.Time, age time.Duration, limit int) (int64, error) {
	if limit < 1 {
		return 0, errors.New("cable: invalid trim batch")
	}
	switch p.DB.Dialect() {
	case arel.PostgreSQL:
		if before != nil {
			cutoff := trimCutoff(*before, time.Microsecond)
			before = &cutoff
		}
		return p.trimPostgres(ctx, before, age, limit)
	case arel.SQLite:
		var stamp *float64
		if before != nil {
			cutoff := float64(trimCutoff(*before, time.Millisecond).UnixMilli()) / 1000
			stamp = &cutoff
		}
		return p.trimSQLite(ctx, stamp, age, limit)
	default:
		return 0, record.ErrDialectMismatch
	}
}

// BroadcastBatch appends all messages atomically.
func (p Log) BroadcastBatch(ctx context.Context, batch []Broadcast) error {
	if len(batch) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, b := range batch {
		if err := validateTopic(b.Topic); err != nil {
			return err
		}
	}
	var err error
	switch p.DB.Dialect() {
	case arel.PostgreSQL:
		err = p.broadcastPostgres(ctx, batch)
	case arel.SQLite:
		err = p.broadcastSQLite(ctx, batch)
	default:
		return record.ErrDialectMismatch
	}
	if err != nil || p.Hub == nil {
		return err
	}
	// The caller may reuse the batch before commit. Retain only distinct
	// topic names so a large payload never lives as long as the transaction.
	topics := make(map[string]struct{})
	for _, b := range batch {
		topics[b.Topic] = struct{}{}
	}
	return p.afterCommit(func() {
		for topic := range topics {
			p.Hub.Signal(topic)
		}
	})
}

func (p Log) readMany(ctx context.Context, cursors []cursor, limit int) ([]readResult, error) {
	switch p.DB.Dialect() {
	case arel.PostgreSQL:
		return p.readPostgres(ctx, cursors, limit)
	case arel.SQLite:
		return p.readSQLite(ctx, cursors, limit)
	default:
		return nil, record.ErrDialectMismatch
	}
}
