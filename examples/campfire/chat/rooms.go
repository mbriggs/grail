package chat

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

func activeMemberships(user int64) sqlite.Relation[Membership] {
	return Memberships.Join(activeUser()).Where(Memberships.UserID.Eq(user))
}

func accessibleRoom(user, id int64) sqlite.Relation[Room] {
	access := activeMemberships(user).Where(Memberships.RoomID.Eq(id))
	return Rooms.Where(Rooms.ID.InQuery(Memberships.RoomID.SelectFrom(access)))
}

// RoomFor includes direct rooms. A ban keeps the membership but revokes access.
func RoomFor(ctx context.Context, db sqlite.DB, user, id int64) (Room, error) {
	return loadRoom(ctx, db, accessibleRoom(user, id))
}

func loadRoom(ctx context.Context, db sqlite.DB, rooms sqlite.Relation[Room]) (Room, error) {
	room, err := rooms.Take(ctx, db)
	if err != nil {
		return Room{}, err
	}
	return *room, nil
}

func FirstRoom(ctx context.Context, db sqlite.DB, user int64) (int64, error) {
	rooms := activeMemberships(user).Order(Memberships.RoomID.Asc())
	return sqlite.Pick(ctx, db, Memberships.RoomID.SelectFrom(rooms))
}

func NewestRoom(ctx context.Context, db sqlite.DB, user int64) (int64, error) {
	rooms := activeMemberships(user).Order(Memberships.RoomID.Desc())
	return sqlite.Pick(ctx, db, Memberships.RoomID.SelectFrom(rooms))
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
	return arel.Scalar[*Membership](id.SelectFrom(visit)).Coalesce(id).SelectFrom(first)
}

type Timeline struct {
	Posts                       []Post
	Name, Type                  string
	HasEmoji, VoiceNotesEnabled bool
	Involvement                 Involvement
}

func (h Timeline) Direct() bool { return h.Type == Direct }

// Timeline reads the room and its initial message page in one snapshot.
// Release the reader before signing the stream and rendering the page.
func (h History) Timeline(ctx context.Context, db *sql.DB) (Timeline, error) {
	return sqlite.Snapshot(ctx, db, func(reader sqlite.DB) (Timeline, error) {
		return h.timeline(ctx, reader)
	})
}

func (h History) timeline(ctx context.Context, db sqlite.DB) (Timeline, error) {
	var page Timeline
	const query = "SELECT " + roomTitle + ", r.type, m.involvement, EXISTS(SELECT 1 FROM custom_emojis), (SELECT voice_notes_enabled FROM accounts WHERE id=1)" + roomAccess + " AND r.id=?"
	err := sqlite.ScanRow(ctx, db, query, []any{h.Viewer, h.Room},
		&page.Name, &page.Type, &page.Involvement.Mode, &page.HasEmoji, &page.VoiceNotesEnabled)
	if err != nil {
		return Timeline{}, err
	}
	page.Involvement.RoomID, page.Involvement.Direct = h.Room, page.Direct()
	page.Posts, err = h.readPage(ctx, db, true)
	if err != nil {
		return Timeline{}, err
	}
	return page, nil
}

func Member(ctx context.Context, db sqlite.DB, user, room int64) (bool, error) {
	return activeMemberships(user).Where(Memberships.RoomID.Eq(room)).Exists(ctx, db)
}

func activeUser() arel.Join[*Membership] {
	active, id := accounts.ActiveUsers()
	return arel.On(Memberships.UserID, active, id)
}
