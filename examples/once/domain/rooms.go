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

func RoomHeader(ctx context.Context, db *sql.DB, user, room int64) (string, bool, error) {
	var name string
	var admin bool
	const query = "SELECT " + roomTitle + ", viewer.role='administrator'" + roomAccess + " AND r.id=?"
	err := db.QueryRowContext(ctx, query, user, room).Scan(&name, &admin)
	return name, admin, err
}

func Member(ctx context.Context, db *sql.DB, user, room int64) (bool, error) {
	return Memberships.Where(Memberships.UserID.Eq(user), Memberships.RoomID.Eq(room)).Exists(ctx, db)
}
