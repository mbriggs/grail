package domain

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/record/sqlite"
)

// LastRoom falls back to the first accessible room if the cookie is stale.
func LastRoom(ctx context.Context, db *sql.DB, user, preferred int64) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `SELECT room_id FROM memberships WHERE user_id=?
 ORDER BY room_id=? DESC,room_id LIMIT 1`, user, preferred).Scan(&id)
	return id, err
}

type Header struct {
	Name, ViewerName                           string
	Admin, HasEmoji, Direct, VoiceNotesEnabled bool
}

func RoomHeader(ctx context.Context, db *sql.DB, user, room int64) (Header, error) {
	var h Header
	const query = "SELECT " + roomTitle + ", viewer.name, viewer.role='administrator', EXISTS(SELECT 1 FROM custom_emojis), r.type='Rooms::Direct', (SELECT voice_notes_enabled FROM accounts WHERE id=1)" + roomAccess + " AND r.id=?"
	err := db.QueryRowContext(ctx, query, user, room).Scan(&h.Name, &h.ViewerName, &h.Admin, &h.HasEmoji, &h.Direct, &h.VoiceNotesEnabled)
	return h, err
}

func Member(ctx context.Context, db sqlite.DB, user, room int64) (bool, error) {
	return Memberships.Where(Memberships.UserID.Eq(user), Memberships.RoomID.Eq(room)).Exists(ctx, db)
}
