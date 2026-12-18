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

func accessibleRoom(user, id int64) sqlite.Relation[Room] {
	access := activeMemberships(user).Where(Memberships.RoomID.Eq(id))
	return Rooms.Where(Rooms.ID.InQuery(Memberships.RoomID.SelectFrom(access.Query())))
}

// RoomFor includes direct rooms. A ban keeps the membership but revokes access.
func RoomFor(ctx context.Context, db sqlite.DB, user, id int64) (Room, error) {
	return accessibleRoom(user, id).Take(ctx, db)
}

func FirstRoom(ctx context.Context, db sqlite.DB, user int64) (int64, error) {
	rooms := activeMemberships(user).Order(Memberships.RoomID.Asc())
	return sqlite.Pick(ctx, db, Memberships.RoomID.SelectFrom(rooms.Query()))
}

func NewestRoom(ctx context.Context, db sqlite.DB, user int64) (int64, error) {
	rooms := activeMemberships(user).Order(Memberships.RoomID.Desc())
	return sqlite.Pick(ctx, db, Memberships.RoomID.SelectFrom(rooms.Query()))
}

// LastRoom falls back to the first accessible room if the cookie is stale.
func LastRoom(ctx context.Context, db sqlite.DB, user, preferred int64) (int64, error) {
	return sqlite.Pick(ctx, db, lastRoomQuery(user, preferred))
}

// Probe the preferred membership separately so choosing it never requires
// sorting the user's entire room list. Both reads share the active user check.
func lastRoomQuery(user, preferred int64) arel.Projection[int64] {
	id := Memberships.RoomID
	visit := Memberships.Where(Memberships.UserID.Eq(user), id.Eq(preferred))
	first := activeMemberships(user).Order(id.Asc())
	return arel.Scalar[*Membership](id.SelectFrom(visit.Query())).Coalesce(id).SelectFrom(first.Query())
}

type Header struct {
	Name, Type, LogoVersion     string
	HasEmoji, VoiceNotesEnabled bool
	Involvement                 Involvement
}

func (h Header) Direct() bool { return h.Type == Direct }

func RoomHeader(ctx context.Context, db *sql.DB, user, room int64) (Header, error) {
	var h Header
	const query = "SELECT " + roomTitle + ", r.type, m.involvement, " + accounts.LogoVersionSQL + ", EXISTS(SELECT 1 FROM custom_emojis), (SELECT voice_notes_enabled FROM accounts WHERE id=1)" + roomAccess + " AND r.id=?"
	err := db.QueryRowContext(ctx, query, user, room).Scan(&h.Name, &h.Type, &h.Involvement.Mode, &h.LogoVersion, &h.HasEmoji, &h.VoiceNotesEnabled)
	h.Involvement.RoomID, h.Involvement.Direct = room, h.Direct()
	return h, err
}

func Member(ctx context.Context, db sqlite.DB, user, room int64) (bool, error) {
	return activeMemberships(user).Where(Memberships.RoomID.Eq(room)).Exists(ctx, db)
}

func activeUser() arel.Join[*Membership] {
	active, id := accounts.ActiveUsers()
	return arel.On(Memberships.UserID, active, id)
}
