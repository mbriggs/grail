package cable

import (
	"context"
	"encoding/json/v2"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

// SQLite stores broadcasts in the supplied SQLite database or transaction.
type SQLite struct {
	DB record.DB
	// Hub wakes local readers of this database after a successful broadcast
	// on a pool or the outer commit of a managed transaction.
	// Other handles, including raw *sql.Tx, rely on polling.
	Hub *Hub
}

type sqliteHubKey struct{}

// WithSQLiteHub supplies local wakeups for SQLite broadcasts made with ctx.
// Use it at the entry to a request or worker that writes to one database.
// An explicit SQLite.Hub takes precedence.
func WithSQLiteHub(ctx context.Context, hub *Hub) context.Context {
	return context.WithValue(ctx, sqliteHubKey{}, hub)
}

func (p SQLite) localHub(ctx context.Context) *Hub {
	if p.Hub != nil {
		return p.Hub
	}
	h, _ := ctx.Value(sqliteHubKey{}).(*Hub)
	return h
}

func (p SQLite) afterCommit(f func()) error {
	err := record.AfterCommit(p.DB, f)
	// A borrowed native transaction or connection may still roll back.
	// Polling readers will discover its messages after the owner commits.
	if errors.Is(err, record.ErrUnmanagedTransaction) {
		return nil
	}
	return err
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
	if p.DB.Dialect() != arel.SQLite {
		return 0, record.ErrDialectMismatch
	}
	err := record.ScanRow(ctx, p.DB, `INSERT INTO grail_cable_messages(topic,position,payload)
 VALUES(?1,coalesce((SELECT position FROM grail_cable_topics WHERE topic=?1),0)+1,?2)
 RETURNING position`, []any{topic, payload}, &position)
	if err == nil {
		if hub := p.localHub(ctx); hub != nil {
			err = p.afterCommit(func() { hub.signal(topic) })
		}
	}
	return position, err
}

func (p SQLite) Head(ctx context.Context, topic string) (int64, error) {
	if err := validateTopic(topic); err != nil {
		return 0, err
	}
	var pos int64
	if p.DB.Dialect() != arel.SQLite {
		return 0, record.ErrDialectMismatch
	}
	err := record.ScanRow(ctx, p.DB, "SELECT coalesce((SELECT position FROM grail_cable_topics WHERE topic=?),0)", []any{topic}, &pos)
	return pos, err
}

func (p SQLite) Read(ctx context.Context, topic string, after int64, limit int) (messages []Message, failure error) {
	if err := validateRead(topic, after, limit); err != nil {
		return nil, err
	}
	if p.DB.Dialect() != arel.SQLite {
		return nil, record.ErrDialectMismatch
	}
	rows, err := p.DB.Query(ctx, `SELECT h.position,m.position,m.payload
 FROM (SELECT coalesce((SELECT position FROM grail_cable_topics WHERE topic=?1),0) AS position) h
 LEFT JOIN (SELECT position,payload FROM grail_cable_messages
 WHERE topic=?1 AND position>?2 ORDER BY position LIMIT ?3) m ON true
 ORDER BY m.position`, topic, after, limit)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	return collect(rows, after, limit)
}

func (p SQLite) Trim(ctx context.Context, before time.Time, limit int) (int64, error) {
	cutoff := float64(trimCutoff(before, time.Millisecond).UnixMilli()) / 1000
	return p.trim(ctx, &cutoff, 0, limit)
}

// TrimOlderThan measures retention using the database clock.
func (p SQLite) TrimOlderThan(ctx context.Context, age time.Duration, limit int) (int64, error) {
	if age <= 0 {
		return 0, errors.New("cable: expected positive retention")
	}
	return p.trim(ctx, nil, age, limit)
}

func (p SQLite) trim(ctx context.Context, before *float64, age time.Duration, limit int) (int64, error) {
	if limit < 1 {
		return 0, errors.New("cable: invalid trim batch")
	}
	const expired = ` FROM grail_cable_messages
 WHERE created_at < coalesce(?,(round(unixepoch('subsec')*1000)-?)/1000.0)`
	// Idle pool sweeps can use the expiry index without taking SQLite's
	// writer lock. Keep transactions single-statement to avoid upgrading
	// a read snapshot. The delete always rechecks eligibility.
	if p.DB.Dialect() != arel.SQLite {
		return 0, record.ErrDialectMismatch
	}
	if _, tx := p.DB.(record.Tx); !tx && p.DB.Callbacks() != (record.TransactionCallbacks{}) {
		var due bool
		err := record.ScanRow(ctx, p.DB, "SELECT EXISTS(SELECT 1"+expired+")", []any{before, age.Milliseconds()}, &due)
		if err != nil || !due {
			return 0, err
		}
	}
	return p.DB.Exec(ctx, `DELETE FROM grail_cable_messages WHERE (topic,position) IN (
 SELECT topic,position`+expired+`
 ORDER BY created_at,topic,position LIMIT ?)`, before, age.Milliseconds(), limit)
}

// BroadcastBatch computes positions before the first insert fires its
// trigger. One statement keeps the batch atomic on connections and transactions.
func (p SQLite) BroadcastBatch(ctx context.Context, batch []Broadcast) error {
	if len(batch) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var size int64
	for _, b := range batch {
		size += int64(len(b.Payload))
		if err := validateTopic(b.Topic); err != nil {
			return err
		}
	}
	var input string
	var args []any
	// Prefer direct binds for ordinary batches and avoid an extra large
	// payload copy whenever the pairs still fit SQLite's variable limit.
	if len(batch) <= 1024 || (size > 16<<20 && len(batch) <= 32766/2) {
		input, args = batchValues(batch)
	} else {
		var err error
		input, args, err = packedInput(batch, size)
		if err != nil {
			return err
		}
	}
	if p.DB.Dialect() != arel.SQLite {
		return record.ErrDialectMismatch
	}
	_, err := p.DB.Exec(ctx, `WITH input(topic,body,ord) AS (`+input+`), positioned AS MATERIALIZED (
 SELECT topic,coalesce(position,0)+row_number() OVER (PARTITION BY topic ORDER BY ord) AS pos,body,ord
 FROM input LEFT JOIN grail_cable_topics USING(topic)
 ) INSERT INTO grail_cable_messages(topic,position,payload)
 SELECT topic,pos,body FROM positioned ORDER BY ord`, args...)
	if err != nil {
		return err
	}
	hub := p.localHub(ctx)
	if hub == nil {
		return nil
	}
	// The caller may reuse the batch before commit. Retain only distinct
	// topic names so a large payload never lives as long as the transaction.
	topics := make(map[string]struct{})
	for _, b := range batch {
		topics[b.Topic] = struct{}{}
	}
	return p.afterCommit(func() {
		for topic := range topics {
			hub.signal(topic)
		}
	})
}

func batchValues(batch []Broadcast) (string, []any) {
	args := make([]any, 0, len(batch)*2)
	var sql strings.Builder
	sql.Grow(7 + 12*len(batch))
	sql.WriteString("VALUES ")
	for i, b := range batch {
		if i > 0 {
			sql.WriteByte(',')
		}
		sql.WriteString("(?,?," + strconv.Itoa(i) + ")")
		if b.Payload == nil {
			b.Payload = []byte{}
		}
		args = append(args, b.Topic, b.Payload)
	}
	return sql.String(), args
}

// SQLite substr counts bytes on BLOBs and starts at one. Keep the
// binary bytes separate from the JSON index, including empty payloads.
func packedInput(batch []Broadcast, size int64) (string, []any, error) {
	if size > math.MaxInt32 {
		return "", nil, errors.New("cable: batch exceeds SQLite blob size")
	}
	type entry struct {
		Topic       string
		Start, Size int
	}
	index := make([]entry, len(batch))
	data := make([]byte, 0, size)
	for i, b := range batch {
		index[i] = entry{b.Topic, len(data) + 1, len(b.Payload)}
		data = append(data, b.Payload...)
	}
	meta, err := json.Marshal(index)
	if err != nil {
		return "", nil, err
	}
	return `SELECT value->>'Topic',coalesce(substr(?2,value->>'Start',value->>'Size'),x''),key
 FROM json_each(?1)`, []any{string(meta), data}, nil
}

// Only the native reader and a valid encrypted log can skip an idle read.
// An invalid encryption configuration must still fail on an empty topic.
func sqliteReader(reader batchReader) (SQLite, bool) {
	switch db := reader.(type) {
	case SQLite:
		return db, true
	case *SQLite:
		return *db, true
	case EncryptedLog:
		return db.sqliteReader()
	case *EncryptedLog:
		return db.sqliteReader()
	}
	return SQLite{}, false
}

func (l EncryptedLog) sqliteReader() (SQLite, bool) {
	db, ok := l.store.(SQLite)
	return db, ok && l.validateSize(0) == nil
}

// The ordinal comes from the bound JSON array. Two subscribers can have
// different positions on the same topic. Keep both in the result.
func (p SQLite) heads(ctx context.Context, cursors []cursor) (_ []int64, failure error) {
	topics := make([]string, len(cursors))
	for i, c := range cursors {
		topics[i] = c.topic
	}
	data, err := json.Marshal(topics)
	if err != nil {
		return nil, err
	}
	if p.DB.Dialect() != arel.SQLite {
		return nil, record.ErrDialectMismatch
	}
	rows, err := p.DB.Query(ctx, `SELECT i.key, coalesce(t.position, 0)
 FROM json_each(?) i LEFT JOIN grail_cable_topics t ON t.topic = i.value`, string(data))
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	heads := make([]int64, len(cursors))
	var i int
	var position int64
	for rows.Next() {
		if err := rows.Scan(&i, &position); err != nil {
			return nil, err
		}
		heads[i] = position
	}
	return heads, rows.Err()
}

// A bounded primary-key range per cursor avoids ranking the entire backlog.
// Any missing position within the range is a retention gap.
func (p SQLite) readMany(ctx context.Context, cursors []cursor, limit int) (_ []readResult, failure error) {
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
	if p.DB.Dialect() != arel.SQLite {
		return nil, record.ErrDialectMismatch
	}
	rows, err := p.DB.Query(ctx, sql.String(), args...)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	return collectMany(rows, cursors, limit)
}
