package chat

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func activeMemberships(user int64) record.Collection[Membership] {
	return Memberships.Join(activeUser()).Where(Memberships.UserID.Eq(user))
}

func accessibleRoom(user, id int64) record.Collection[Room] {
	access := activeMemberships(user).Where(Memberships.RoomID.Eq(id))
	return Rooms.Where(Rooms.ID.InQuery(Memberships.RoomID.SelectFrom(access)))
}

// RoomFor includes direct rooms. A ban keeps the membership but revokes access.
func RoomFor(ctx context.Context, db record.DB, user, id int64) (Room, error) {
	return loadRoom(ctx, db, accessibleRoom(user, id))
}

func loadRoom(ctx context.Context, db record.DB, rooms record.Collection[Room]) (Room, error) {
	room, err := rooms.Take(ctx, db)
	if err != nil {
		return Room{}, err
	}
	return *room, nil
}

func FirstRoom(ctx context.Context, db record.DB, user int64) (int64, error) {
	rooms := activeMemberships(user).Order(Memberships.RoomID.Asc())
	return record.Pick(ctx, db, Memberships.RoomID.SelectFrom(rooms))
}

func NewestRoom(ctx context.Context, db record.DB, user int64) (int64, error) {
	rooms := activeMemberships(user).Order(Memberships.RoomID.Desc())
	return record.Pick(ctx, db, Memberships.RoomID.SelectFrom(rooms))
}

// LastRoom falls back to the first accessible room if the cookie is stale.
func LastRoom(ctx context.Context, db record.DB, user, preferred int64) (int64, error) {
	return record.Pick(ctx, db, lastRoomQuery(user, preferred))
}

// Probe the preferred membership separately so choosing it never requires
// sorting the user's entire room list. Both reads share the active user check.
func lastRoomQuery(user, preferred int64) arel.Projection[int64] {
	id := Memberships.RoomID
	visit := Memberships.Where(Memberships.UserID.Eq(user), id.Eq(preferred))
	first := activeMemberships(user).Order(id.Asc())
	return arel.Scalar[*Membership](id.SelectFrom(visit)).Coalesce(arel.ColumnOf(id)).SelectFrom(arel.Query(first))
}

type Timeline struct {
	Name, Type                  string
	Posts                       []Post
	Involvement                 Involvement
	HasEmoji, VoiceNotesEnabled bool
}

func (h Timeline) Direct() bool { return h.Type == Direct }

// Kind is what a reader calls this conversation.
func (h Timeline) Kind() string {
	if h.Direct() {
		return "Ping"
	}
	return "room"
}

// Timeline reads the room and its initial message page in one snapshot.
// Release the reader before signing the stream and rendering the page.
func (h History) Timeline(ctx context.Context, db record.DB) (Timeline, error) {
	return sqlite.Snapshot(ctx, db, func(reader record.DB) (Timeline, error) {
		return h.timeline(ctx, reader)
	})
}

func (h History) timeline(ctx context.Context, db record.DB) (Timeline, error) {
	row, err := roomHeader(ctx, db, h.Viewer, h.Room)
	if err != nil {
		return Timeline{}, err
	}
	page := Timeline{Name: row.Name, Type: row.Kind, HasEmoji: row.HasEmoji, VoiceNotesEnabled: row.VoiceNotesEnabled, Involvement: Involvement{Mode: row.Involvement}}
	page.Involvement.RoomID, page.Involvement.Direct = h.Room, page.Direct()
	page.Posts, err = h.readPage(ctx, db, true)
	if err != nil {
		return Timeline{}, err
	}
	return page, nil
}

func Member(ctx context.Context, db record.DB, user, room int64) (bool, error) {
	return activeMemberships(user).Where(Memberships.RoomID.Eq(room)).Exists(ctx, db)
}

func activeUser() arel.Join[*Membership] {
	active, id := accounts.ActiveUsers()
	return arel.On(arel.ColumnOf(Memberships.UserID), active, id)
}
