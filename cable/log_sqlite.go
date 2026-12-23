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

func (p Log) trimSQLite(ctx context.Context, before *float64, age time.Duration, limit int) (int64, error) {
	const expired = ` FROM grail_cable_messages
 WHERE created_at < coalesce(?,(round(unixepoch('subsec')*1000)-?)/1000.0)`
	// Idle pool sweeps can use the expiry index without taking SQLite's
	// writer lock. Keep transactions single-statement to avoid upgrading
	// a read snapshot. The delete always rechecks eligibility.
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
// Insert in primary key order. Input order scatters a large batch across the
// table and spills SQLite's page cache.
func (p Log) broadcastSQLite(ctx context.Context, batch []Broadcast) error {
	var size int64
	for _, b := range batch {
		size += int64(len(b.Payload))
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
	_, err := p.DB.Exec(ctx, `WITH input(topic,body,ord) AS (`+input+`), positioned AS MATERIALIZED (
 SELECT topic,coalesce(position,0)+row_number() OVER (PARTITION BY topic ORDER BY ord) AS pos,body
 FROM input LEFT JOIN grail_cable_topics USING(topic)
 ) INSERT INTO grail_cable_messages(topic,position,payload)
 SELECT topic,pos,body FROM positioned ORDER BY topic,pos`, args...)
	return err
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
func sqliteReader(reader batchReader) (Log, bool) {
	switch db := reader.(type) {
	case Log:
		return db, db.DB.Dialect() == arel.SQLite
	case *Log:
		return *db, db.DB.Dialect() == arel.SQLite
	case EncryptedLog:
		return db.sqliteReader()
	case *EncryptedLog:
		return db.sqliteReader()
	}
	return Log{}, false
}

func (l EncryptedLog) sqliteReader() (Log, bool) {
	db, ok := l.store.(Log)
	return db, ok && db.DB.Dialect() == arel.SQLite && l.validateSize(0) == nil
}

// The ordinal comes from the bound JSON array. Two subscribers can have
// different positions on the same topic. Keep both in the result.
func (p Log) heads(ctx context.Context, cursors []cursor) (_ []int64, failure error) {
	topics := make([]string, len(cursors))
	for i, c := range cursors {
		topics[i] = c.topic
	}
	data, err := json.Marshal(topics)
	if err != nil {
		return nil, err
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
func (p Log) readSQLite(ctx context.Context, cursors []cursor, limit int) (_ []readResult, failure error) {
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
	rows, err := p.DB.Query(ctx, sql.String(), args...)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	return collectMany(rows, cursors, limit)
}
