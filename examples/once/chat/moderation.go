package chat

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// BannedContent deletes one page per transaction. A later page, the
// broadcasts and acknowledgement commit together with the deletions.
func BannedContent(db *sql.DB, render func(Post) ([]byte, error)) job.Poll {
	return accounts.Removals.PollTx(db, func(ctx context.Context, tx *sqlite.Tx, _ int64, task accounts.Removal) error {
		const limit = 50
		rows, err := tx.QueryContext(ctx, `DELETE FROM messages WHERE id IN (
 SELECT id FROM messages WHERE creator_id=? AND id<=? ORDER BY id LIMIT ?)
 RETURNING id, room_id`, task.User, task.Through, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		var changes []cable.Broadcast
		for rows.Next() {
			var post Post
			if err := rows.Scan(&post.ID, &post.RoomID); err != nil {
				return err
			}
			payload, err := render(post)
			if err != nil {
				return err
			}
			changes = append(changes, cable.Broadcast{Topic: Topic(post.RoomID), Payload: payload})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := (cable.SQLite{DB: tx}).BroadcastBatch(ctx, changes); err != nil {
			return err
		}
		if len(changes) == limit {
			return accounts.Removals.Enqueue(ctx, tx, task)
		}
		return nil
	})
}
