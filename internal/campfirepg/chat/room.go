package chat

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

// AccessibleRooms includes rooms reached through membership, even if the
// user did not create them. Users.Rooms alone follows creator_id.
func (u User) AccessibleRooms() record.Relation[Room] {
	return Users.RoomsThroughMemberships.For(u)
}

// LandingRoom prefers the last visit only within the user's current memberships.
func (u User) LandingRoom(ctx context.Context, db record.DB, last int64) (Room, error) {
	preferred := arel.Values(Rooms.ID, last).KeepOthers()
	return u.AccessibleRooms().InOrderOf(preferred).Order(Rooms.CreatedAt.Asc(), Rooms.ID.Asc()).First(ctx, db)
}

// RoomList gets participant names only for directs. Loading every open
// room's users would multiply the size of the sidebar by the account size.
func (u User) RoomList(ctx context.Context, db record.DB) ([]Room, error) {
	// Keep a single membership query for both sidebar sections. Shared
	// rooms have no activity sort key, so their names determine the order.
	activity := arel.Cases[*Room, time.Time]{}.WhenExpr(Rooms.Kind.Eq("direct"), Rooms.UpdatedAt).End()
	rooms, err := u.AccessibleRooms().Order(activity.Desc().NullsLast(), Rooms.Name.Lower().Asc(), Rooms.ID.Asc()).All(ctx, db)
	if err != nil {
		return nil, err
	}
	var directs []Room
	for _, room := range rooms {
		if room.Kind == "direct" {
			directs = append(directs, room)
		}
	}
	if len(directs) == 0 {
		return rooms, nil
	}
	if err := record.Preload(ctx, db, directs, Rooms.UsersThroughMemberships.Excluding(u)); err != nil {
		return nil, err
	}
	for i := range rooms {
		if rooms[i].Kind != "direct" {
			continue
		}
		var names []string
		for _, person := range directs[0].UsersThroughMemberships {
			names = append(names, person.Name)
		}
		directs = directs[1:]
		if len(names) == 0 {
			names = append(names, u.Name)
		}
		slices.Sort(names)
		rooms[i].Name = strings.Join(names, ", ")
	}
	return rooms, nil
}
