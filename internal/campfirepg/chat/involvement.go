package chat

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record"
)

var ErrInvolvement = errors.New("choose a notification setting for this room")

type RoomNotifications struct {
	RoomID            int64
	Kind, Involvement string
}

func (n RoomNotifications) Choices() []string { return involvements(n.Kind) }

// Keep the order of Campfire's notification bell.
// A direct conversation always remains in the sidebar.
func involvements(kind string) []string {
	if kind == "direct" {
		return []string{"everything", "nothing"}
	}
	return []string{"mentions", "everything", "nothing", "invisible"}
}

func (u User) membership(room int64) record.Relation[Membership] {
	return Memberships.Where(Memberships.RoomID.Eq(room), Memberships.UserID.Eq(u.ID))
}

func (u User) RoomInvolvement(ctx context.Context, db record.DB, roomID int64) (RoomNotifications, error) {
	q := u.membership(roomID).Join(Memberships.Room.Join("room"))
	return record.Pick(ctx, db, arel.SelectInto(q,
		arel.Into(Memberships.RoomID, func(n *RoomNotifications) *int64 { return &n.RoomID }),
		arel.Into(arel.Ref[*Membership]("room", Rooms.Kind), func(n *RoomNotifications) *string { return &n.Kind }),
		arel.Into(Memberships.Involvement, func(n *RoomNotifications) *string { return &n.Involvement }),
	))
}

// SetInvolvement serializes transitions on this membership. Shared room
// locks exclude roster changes while different members edit preferences.
func (u User) SetInvolvement(ctx context.Context, db record.DB, roomID int64, value string) error {
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := activeActor(ctx, tx, u.ID); err != nil {
			return err
		}
		room, err := Rooms.Where(Rooms.ID.Eq(roomID)).ForShare().First(ctx, tx)
		if err != nil {
			return err
		}
		m, err := u.membership(roomID).ForUpdate().First(ctx, tx)
		if err != nil {
			return err
		}
		if !slices.Contains(involvements(room.Kind), value) {
			return ErrInvolvement
		}
		if m.Involvement == value {
			return nil
		}
		if _, err := Memberships.Update(ctx, tx, m.ID, Memberships.Involvement.Set(value)); err != nil {
			return err
		}
		if room.Kind != "direct" && (m.Involvement == "invisible") != (value == "invisible") {
			return cable.Publish(ctx, tx, fmt.Sprintf("rooms:%d", u.ID))
		}
		return nil
	})
}
