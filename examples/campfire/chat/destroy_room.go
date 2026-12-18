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
			if _, err := Rooms.Where(Rooms.ID.Eq(id)).UpdateAll(ctx, tx, Rooms.Type.Set(Closed)); err != nil {
				return err
			}
		}
		members := Memberships.Where(Memberships.RoomID.Eq(id))
		before, err := sqlite.Pluck(ctx, tx, Memberships.UserID.SelectFrom(members))
		if err != nil {
			return err
		}
		if _, err := members.DeleteAll(ctx, tx); err != nil {
			return err
		}
		if err := refreshDirectories(ctx, tx, before, nil); err != nil {
			return err
		}
		return deletions.Enqueue(ctx, tx, id)
	})
}

// Release the writer between messages. A retry after interruption resumes
// from the remaining rows, including after a lost acknowledgement.
func RoomCleanup(db *sql.DB) job.Poll {
	// A Discord import can restore membership while the job waits or
	// between commits. Check inside each DELETE, including the cascade.
	const abandoned = " AND NOT EXISTS (SELECT 1 FROM memberships WHERE room_id=?1)"
	return deletions.Poll(db, func(ctx context.Context, _ int64, room int64) error {
		for {
			result, err := db.ExecContext(ctx, `DELETE FROM messages WHERE id=(
 SELECT id FROM messages WHERE room_id=?1 ORDER BY created_at,id LIMIT 1)`+abandoned, room)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
		}
		_, err := db.ExecContext(ctx, "DELETE FROM rooms WHERE id=?1"+abandoned, room)
		return err
	})
}
