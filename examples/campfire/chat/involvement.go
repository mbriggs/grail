package chat

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record"
)

var ErrInvolvement = errors.New("choose a notification setting for this room")

// Involvements is the order of the notification settings in Campfire.
// A direct conversation always remains in the sidebar.
func (r Room) Involvements() []string {
	if r.Kind == "direct" {
		return []string{"everything", "nothing"}
	}
	return []string{"mentions", "everything", "nothing", "invisible"}
}

func (u User) membership(room int64) record.Relation[Membership] {
	return Memberships.Where(Memberships.RoomID.Eq(room), Memberships.UserID.Eq(u.ID))
}

func (u User) RoomInvolvement(ctx context.Context, db record.DB, roomID int64) (Membership, error) {
	return u.membership(roomID).Preload(Memberships.Room).First(ctx, db)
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
		if !slices.Contains(room.Involvements(), value) {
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
