package cable

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// SQLite accepts a database/sql connection, transaction or pool.
type SQLite struct {
	DB interface {
		ExecContext(context.Context, string, ...any) (sql.Result, error)
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}
}

// Broadcast uses SQLite's single writer and a trigger to advance the topic
// head atomically with the insert. Trimming cannot reset a position.
func (p SQLite) Broadcast(ctx context.Context, topic string, payload []byte) (int64, error) {
	if err := validateTopic(topic); err != nil {
		return 0, err
	}
	if payload == nil {
		payload = []byte{}
	}
	var position int64
	err := p.DB.QueryRowContext(ctx, `INSERT INTO grail_cable_messages(topic,position,payload)
 VALUES(?1,coalesce((SELECT position FROM grail_cable_topics WHERE topic=?1),0)+1,?2)
 RETURNING position`, topic, payload).Scan(&position)
	return position, err
}

func (p SQLite) Head(ctx context.Context, topic string) (int64, error) {
	if err := validateTopic(topic); err != nil {
		return 0, err
	}
	var pos int64
	err := p.DB.QueryRowContext(ctx, "SELECT coalesce((SELECT position FROM grail_cable_topics WHERE topic=?),0)", topic).Scan(&pos)
	return pos, err
}

func (p SQLite) Read(ctx context.Context, topic string, after int64, limit int) ([]Message, error) {
	if err := validateRead(topic, after, limit); err != nil {
		return nil, err
	}
	rows, err := p.DB.QueryContext(ctx, `SELECT h.position,m.position,m.payload
 FROM (SELECT coalesce((SELECT position FROM grail_cable_topics WHERE topic=?1),0) AS position) h
 LEFT JOIN (SELECT position,payload FROM grail_cable_messages
 WHERE topic=?1 AND position>?2 ORDER BY position LIMIT ?3) m ON true
 ORDER BY m.position`, topic, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collect(rows, after)
}

func (p SQLite) Trim(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit < 1 {
		return 0, errors.New("cable: invalid trim batch")
	}
	result, err := p.DB.ExecContext(ctx, `DELETE FROM grail_cable_messages WHERE (topic,position) IN (
 SELECT topic,position FROM grail_cable_messages WHERE created_at<? ORDER BY created_at LIMIT ?)`, float64(before.UnixMilli())/1000, limit)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// BroadcastBatch computes positions before the first insert fires its
// trigger. One statement keeps the batch atomic on connections and transactions.
func (p SQLite) BroadcastBatch(ctx context.Context, batch []Broadcast) error {
	if len(batch) == 0 {
		return nil
	}
	args := make([]any, 0, len(batch)*2)
	var sql strings.Builder
	sql.WriteString("WITH input(topic,body,ord) AS (VALUES ")
	for i, b := range batch {
		if err := validateTopic(b.Topic); err != nil {
			return err
		}
		if i > 0 {
			sql.WriteByte(',')
		}
		sql.WriteString("(?,?," + strconv.Itoa(i) + ")")
		if b.Payload == nil {
			b.Payload = []byte{}
		}
		args = append(args, b.Topic, b.Payload)
	}
	sql.WriteString(`), positioned AS MATERIALIZED (
 SELECT topic,coalesce(position,0)+row_number() OVER (PARTITION BY topic ORDER BY ord) AS pos,body,ord
 FROM input LEFT JOIN grail_cable_topics USING(topic)
 ) INSERT INTO grail_cable_messages(topic,position,payload)
 SELECT topic,pos,body FROM positioned ORDER BY ord`)
	_, err := p.DB.ExecContext(ctx, sql.String(), args...)
	return err
}

// A bounded primary-key range per cursor avoids ranking the entire backlog.
// Any missing position within the range is a retention gap.
func (p SQLite) readMany(ctx context.Context, cursors []cursor, limit int) ([]readResult, error) {
	args := make([]any, 0, len(cursors)*3)
	var sql strings.Builder
	sql.WriteString("WITH input(ord,topic,pos,last) AS (VALUES ")
	for i, c := range cursors {
		if i > 0 {
			sql.WriteByte(',')
		}
		sql.WriteString("(" + strconv.Itoa(i) + ",?,?,?)")
		last := c.after + min(int64(limit), math.MaxInt64-c.after)
		args = append(args, c.topic, c.after, last)
	}
	sql.WriteString(`) SELECT i.ord,coalesce(t.position,0),m.position,m.payload
 FROM input i LEFT JOIN grail_cable_topics t ON t.topic=i.topic
 LEFT JOIN grail_cable_messages m ON m.topic=i.topic AND m.position>i.pos AND m.position<=i.last
 ORDER BY i.ord,m.position`)
	rows, err := p.DB.QueryContext(ctx, sql.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectMany(rows, cursors)
}
