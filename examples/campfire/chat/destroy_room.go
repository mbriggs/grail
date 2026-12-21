package chat

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record"
)

const deletions sqlitejob.Queue[int64] = "rooms.destroy"

func DestroyRoom(ctx context.Context, store events.Store, user, id int64, namespace string) error {
	return store.DB.Transaction(ctx, func(tx record.Tx) error {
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
		if err := refreshDirectories(ctx, store.In(tx).Log(), revoked, nil); err != nil {
			return err
		}
		return deletions.Enqueue(ctx, tx, id)
	})
}

// RoomCleanup releases the writer between messages. A retry resumes from the
// remaining rows, including after a lost acknowledgement.
func RoomCleanup(db record.DB) (job.Poll, error) {
	// A Discord import can restore membership while the job waits or
	// between commits. Check inside each DELETE, including the cascade.
	return deletions.Handle(func(ctx context.Context, _ int64, room int64) error {
		for {
			n, err := removeAbandonedMessage(ctx, db, room)
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
		}
		return removeAbandonedRoom(ctx, db, room)
	}).Poll(db)
}
