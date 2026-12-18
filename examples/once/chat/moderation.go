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
		changes, err := sqlite.Collect(ctx, tx, `DELETE FROM messages WHERE id IN (
 SELECT id FROM messages WHERE creator_id=? AND id<=? ORDER BY id LIMIT ?)
 RETURNING id, room_id`, []any{task.User, task.Through, limit}, func(row sqlite.Row) (cable.Broadcast, error) {
			var post Post
			if err := row.Scan(&post.ID, &post.RoomID); err != nil {
				return cable.Broadcast{}, err
			}
			payload, err := render(post)
			return cable.Broadcast{Topic: Topic(post.RoomID), Payload: payload}, err
		})
		if err != nil {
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
