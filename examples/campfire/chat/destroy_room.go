package chat

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
)

const deletions sqlitejob.Queue[int64] = "rooms.destroy"

func DestroyRoom(ctx context.Context, db *sql.DB, user, id int64, namespace string) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		room, err := editAccess(ctx, tx, user, id, namespace)
		if err != nil {
			return err
		}
		if !room.CanAdminister {
			return accounts.ErrForbidden
		}
		// Signup takes the same writer lock and joins only open rooms.
		if room.Type == Open {
			if _, updateAllErr := Rooms.Where(Rooms.ID.Eq(id)).UpdateAll(ctx, tx, Rooms.Type.Set(Closed)); updateAllErr != nil {
				return updateAllErr
			}
		}
		revoked, err := revokeMembers(ctx, tx, id, nil)
		if err != nil {
			return err
		}
		if err := refreshDirectories(ctx, tx, revoked, nil); err != nil {
			return err
		}
		return deletions.Enqueue(ctx, tx, id)
	})
}

// RoomCleanup releases the writer between messages. A retry resumes from the
// remaining rows, including after a lost acknowledgement.
func RoomCleanup(db *sql.DB) (job.Poll, error) {
	records := sqlite.Wrap(db)
	// A Discord import can restore membership while the job waits or
	// between commits. Check inside each DELETE, including the cascade.
	return deletions.Handle(func(ctx context.Context, _ int64, room int64) error {
		for {
			n, err := removeAbandonedMessage(ctx, records, room)
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
		}
		return removeAbandonedRoom(ctx, records, room)
	}).Poll(db)
}
