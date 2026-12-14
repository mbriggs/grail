package cable

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Postgres accepts a pgx connection, transaction or pool. A broadcast
// through a transaction commits alongside the corresponding application write.
type Postgres struct {
	DB interface {
		Execer
		Query(context.Context, string, ...any) (pgx.Rows, error)
		QueryRow(context.Context, string, ...any) pgx.Row
	}
}

// Broadcast serializes writers on a topic row until commit. A global sequence
// alone could let a later commit skip a lower outstanding position.
func (p Postgres) Broadcast(ctx context.Context, topic string, payload []byte) (int64, error) {
	if err := validateTopic(topic); err != nil {
		return 0, err
	}
	var position int64
	err := p.DB.QueryRow(ctx, "SELECT grail_cable.broadcast($1,$2)", topic, payload).Scan(&position)
	return position, err
}

func (p Postgres) Head(ctx context.Context, topic string) (int64, error) {
	if err := validateTopic(topic); err != nil {
		return 0, err
	}
	var pos int64
	err := p.DB.QueryRow(ctx, "SELECT coalesce((SELECT position FROM grail_cable.topics WHERE topic=$1),0)", topic).Scan(&pos)
	return pos, err
}

func (p Postgres) Read(ctx context.Context, topic string, after int64, limit int) ([]Message, error) {
	if err := validateRead(topic, after, limit); err != nil {
		return nil, err
	}
	rows, err := p.DB.Query(ctx, `SELECT h.position,m.position,m.payload
 FROM (SELECT coalesce((SELECT position FROM grail_cable.topics WHERE topic=$1),0) AS position) h
 LEFT JOIN (SELECT position,payload FROM grail_cable.messages
 WHERE topic=$1 AND position>$2 ORDER BY position LIMIT $3) m ON true
 ORDER BY m.position`, topic, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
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
	tag, err := p.DB.Exec(ctx, `WITH victims AS (
 SELECT topic,position FROM grail_cable.messages
 WHERE created_at < coalesce($1::timestamptz,statement_timestamp()-$3::interval)
 ORDER BY created_at,topic,position LIMIT $2 FOR UPDATE SKIP LOCKED)
 DELETE FROM grail_cable.messages m USING victims v
 WHERE m.topic=v.topic AND m.position=v.position`, before, limit, pgtype.Interval{Microseconds: age.Microseconds(), Valid: true})
	return tag.RowsAffected(), err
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
 SELECT topic,position+1-row_number() OVER (PARTITION BY topic ORDER BY ord DESC),body,created_at
 FROM input JOIN heads USING(topic) CROSS JOIN stamp ORDER BY ord RETURNING topic
 ) SELECT pg_notify($3,topic) FROM appended GROUP BY topic`, topics, data, Channel)
	return err
}

// Keep each cursor's index seek and limit independent of busy neighbors.
func (p Postgres) readMany(ctx context.Context, cursors []cursor, limit int) ([]readResult, error) {
	topics := make([]string, len(cursors))
	positions := make([]int64, len(cursors))
	for i, c := range cursors {
		topics[i], positions[i] = c.topic, c.after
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
	defer rows.Close()
	return collectMany(rows, cursors, limit)
}
