package domain

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
)

type deletion struct {
	Room    int64
	Members []int64
}

const deletions sqlitejob.Queue[deletion] = "rooms.destroy"

// The namespace is fixed by the route. Only the directs controller lets
// every participant administer the conversation.
func RoomForEdit(ctx context.Context, db sqlite.DB, user, id int64, namespace string) (Room, bool, error) {
	if _, err := Memberships.Find(ctx, db, id, user); err != nil {
		return Room{}, false, err
	}
	room, err := Rooms.Find(ctx, db, id)
	if err != nil {
		return Room{}, false, err
	}
	switch namespace {
	case Direct:
		if room.Type != Direct {
			return Room{}, false, sql.ErrNoRows
		}
	case Open, Closed:
		if !room.Shared() {
			return Room{}, false, sql.ErrNoRows
		}
	case "":
		// The base rooms route uses the ordinary creator/admin rule.
	default:
		return Room{}, false, sql.ErrNoRows
	}
	actor, err := activePeople().Where(Users.ID.Eq(user)).First(ctx, db)
	return room, namespace == Direct || actor.Role == "administrator" || room.CreatorID == user, err
}

func DestroyRoom(ctx context.Context, db *sql.DB, user, id int64, namespace string) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		room, allowed, err := RoomForEdit(ctx, tx, user, id, namespace)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrForbidden
		}
		// Signup takes the same writer lock and joins only open rooms.
		if room.Type == Open {
			if _, err := Rooms.Where(Rooms.ID.Eq(id)).UpdateAll(ctx, tx, Rooms.Type.Set(Closed)); err != nil {
				return err
			}
		}
		members := Memberships.Where(Memberships.RoomID.Eq(id))
		before, err := members.All(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := members.DeleteAll(ctx, tx); err != nil {
			return err
		}
		if err := refreshDirectories(ctx, tx, before, nil); err != nil {
			return err
		}
		task := deletion{Room: id}
		for _, m := range before {
			task.Members = append(task.Members, m.UserID)
		}
		return deletions.Enqueue(ctx, tx, task)
	})
}

// Release the writer between messages. A retry after interruption resumes
// from the remaining rows, including after a lost acknowledgement.
func RoomCleanup(db *sql.DB) job.Poll {
	return deletions.Poll(db, func(ctx context.Context, _ int64, task deletion) error {
		for _, user := range task.Members {
			if err := RemoteUser(user).Disconnect(ctx, cable.SQLite{DB: db}, true); err != nil {
				return err
			}
		}
		for {
			result, err := db.ExecContext(ctx, `DELETE FROM messages WHERE id=(
 SELECT id FROM messages WHERE room_id=? ORDER BY created_at,id LIMIT 1)`, task.Room)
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
		_, err := Rooms.Where(Rooms.ID.Eq(task.Room)).DeleteAll(ctx, db)
		return err
	})
}
