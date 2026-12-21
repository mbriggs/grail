package cable

import (
	"context"
	"strconv"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

func (p Log) trimPostgres(ctx context.Context, before *time.Time, age time.Duration, limit int) (int64, error) {
	return p.DB.Exec(ctx, `WITH victims AS (
 SELECT topic,position FROM grail_cable.messages
 WHERE created_at < coalesce($1::timestamptz,statement_timestamp()-$3::text::interval)
 ORDER BY created_at,topic,position LIMIT $2 FOR UPDATE SKIP LOCKED)
 DELETE FROM grail_cable.messages m USING victims v
 WHERE m.topic=v.topic AND m.position=v.position`, before, limit, strconv.FormatInt(age.Microseconds(), 10)+" microseconds")
}

// BroadcastBatch reserves a consecutive range on each topic. The sorted
// upsert takes topic locks in the same order for overlapping batches.
func (p Log) broadcastPostgres(ctx context.Context, batch []Broadcast) error {
	topics := make([]string, len(batch))
	data := make([][]byte, len(batch))
	for i, b := range batch {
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
 SELECT topic,position-row_number() OVER (PARTITION BY topic ORDER BY ord DESC)+1,body,created_at
 FROM input JOIN heads USING(topic) CROSS JOIN stamp ORDER BY ord RETURNING topic
 ) SELECT pg_notify($3,topic) FROM appended GROUP BY topic`, topics, data, "grail_cable")
	return err
}

// Keep each cursor's index seek and limit independent of busy neighbors.
func (p Log) readPostgres(ctx context.Context, cursors []cursor, limit int) (_ []readResult, failure error) {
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
	defer func() { errtree.Append(&failure, rows.Close()) }()
	return collectMany(rows, cursors, limit)
}
