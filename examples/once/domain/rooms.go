package domain

import (
	"context"
	"database/sql"
)

// LastRoom falls back to the first accessible room if the cookie is stale.
func LastRoom(ctx context.Context, db *sql.DB, user, preferred int64) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `SELECT room_id FROM memberships WHERE user_id=?
 ORDER BY room_id=? DESC,room_id LIMIT 1`, user, preferred).Scan(&id)
	return id, err
}

func RoomName(ctx context.Context, db *sql.DB, user, room int64) (string, error) {
	var name string
	err := db.QueryRowContext(ctx, `SELECT name FROM rooms JOIN memberships ON rooms.id=room_id
 WHERE user_id=? AND room_id=?`, user, room).Scan(&name)
	return name, err
}

func Member(ctx context.Context, db *sql.DB, user, room int64) (bool, error) {
	return Memberships.Where(Memberships.UserID.Eq(user), Memberships.RoomID.Eq(room)).Exists(ctx, db)
}
