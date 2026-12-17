package domain

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/record/sqlite"
)

func NewestRoom(ctx context.Context, db sqlite.DB, user int64) (int64, error) {
	rooms := Memberships.Where(Memberships.UserID.Eq(user)).Order(Memberships.RoomID.Desc())
	return sqlite.Pick(ctx, db, Memberships.RoomID.SelectFrom(rooms.Query()))
}

// LastRoom falls back to the first accessible room if the cookie is stale.
func LastRoom(ctx context.Context, db *sql.DB, user, preferred int64) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `SELECT room_id FROM memberships WHERE user_id=?
 ORDER BY room_id=? DESC,room_id LIMIT 1`, user, preferred).Scan(&id)
	return id, err
}

type Header struct {
	Name, ViewerName, Type, LogoVersion string
	HasEmoji, VoiceNotesEnabled         bool
}

func (h Header) Direct() bool { return h.Type == Direct }

func RoomHeader(ctx context.Context, db *sql.DB, user, room int64) (Header, error) {
	var h Header
	const query = "SELECT " + roomTitle + ", viewer.name, r.type, " + logoVersion + ", EXISTS(SELECT 1 FROM custom_emojis), (SELECT voice_notes_enabled FROM accounts WHERE id=1)" + roomAccess + " AND r.id=?"
	err := db.QueryRowContext(ctx, query, user, room).Scan(&h.Name, &h.ViewerName, &h.Type, &h.LogoVersion, &h.HasEmoji, &h.VoiceNotesEnabled)
	return h, err
}

func Member(ctx context.Context, db sqlite.DB, user, room int64) (bool, error) {
	active := Memberships.User.Where(Users.Status.Eq("active"))
	return Memberships.Join(active.Join("viewer")).Where(Memberships.UserID.Eq(user), Memberships.RoomID.Eq(room)).Exists(ctx, db)
}
