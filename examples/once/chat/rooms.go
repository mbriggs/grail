package chat

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

func activeMemberships(user int64) sqlite.Relation[Membership] {
	return Memberships.Join(activeUser()).Where(Memberships.UserID.Eq(user))
}

func NewestRoom(ctx context.Context, db sqlite.DB, user int64) (int64, error) {
	rooms := activeMemberships(user).Order(Memberships.RoomID.Desc())
	return sqlite.Pick(ctx, db, Memberships.RoomID.SelectFrom(rooms.Query()))
}

// LastRoom falls back to the first accessible room if the cookie is stale.
func LastRoom(ctx context.Context, db sqlite.DB, user, preferred int64) (int64, error) {
	first := arel.Values(Memberships.RoomID, preferred).KeepOthers()
	rooms := activeMemberships(user).InOrderOf(first).Order(Memberships.RoomID.Asc())
	return sqlite.Pick(ctx, db, Memberships.RoomID.SelectFrom(rooms.Query()))
}

type Header struct {
	Name, ViewerName, Type, LogoVersion string
	HasEmoji, VoiceNotesEnabled         bool
}

func (h Header) Direct() bool { return h.Type == Direct }

func RoomHeader(ctx context.Context, db *sql.DB, user, room int64) (Header, error) {
	var h Header
	const query = "SELECT " + roomTitle + ", viewer.name, r.type, " + accounts.LogoVersionSQL + ", EXISTS(SELECT 1 FROM custom_emojis), (SELECT voice_notes_enabled FROM accounts WHERE id=1)" + roomAccess + " AND r.id=?"
	err := db.QueryRowContext(ctx, query, user, room).Scan(&h.Name, &h.ViewerName, &h.Type, &h.LogoVersion, &h.HasEmoji, &h.VoiceNotesEnabled)
	return h, err
}

func Member(ctx context.Context, db sqlite.DB, user, room int64) (bool, error) {
	return activeMemberships(user).Where(Memberships.RoomID.Eq(room)).Exists(ctx, db)
}

func activeUser() arel.Join[*Membership] {
	active, id := accounts.ActiveUsers()
	return arel.On(Memberships.UserID, active, id)
}
