package chat

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// BannedContent deletes one page per transaction. A later page, the
// broadcasts and acknowledgement commit together with the deletions.
func BannedContent(db *sql.DB, render RemovePost) (job.Poll, error) {
	return accounts.Removals.HandleTx(func(ctx context.Context, tx *sqlite.Tx, _ int64, task accounts.Removal) error {
		const limit = 50
		removed, err := deleteBannedPage(ctx, tx, task.User, task.Through, limit)
		if err != nil {
			return err
		}
		changes := make([]cable.Broadcast, len(removed))
		for i, m := range removed {
			payload, err := render(m.ID)
			if err != nil {
				return err
			}
			changes[i] = cable.Broadcast{Topic: Topic(m.RoomID), Payload: payload}
		}
		if err := (cable.SQLite{DB: tx}).BroadcastBatch(ctx, changes); err != nil {
			return err
		}
		if len(changes) == limit {
			return accounts.Removals.Enqueue(ctx, tx, task)
		}
		return nil
	}).Poll(db)
}
