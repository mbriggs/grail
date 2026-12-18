package chat

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

// Direct includes the sender even when no other participants were selected.
// Lock only this set across workers. A hash collision merely serializes two
// lookups. The exact membership comparison determines the result.
func (u User) Direct(ctx context.Context, db record.DB, others ...int64) (Room, error) {
	ids := append([]int64{u.ID}, others...)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	return record.Transaction(ctx, db, func(tx pgx.Tx) (Room, error) {
		if _, err := activeActor(ctx, tx, u.ID); err != nil {
			return Room{}, err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(($1::bigint[])::text,0))`, ids); err != nil {
			return Room{}, err
		}
		members := Memberships.Where(Memberships.RoomID.Expr().EqExpr(arel.Ref[*Membership]("r", Rooms.ID))).Order(Memberships.UserID.Asc())
		participants := arel.ArrayFrom[*Room](Memberships.UserID.SelectFrom(members))
		rooms := Rooms.As("r").Join(Rooms.Memberships.Join("m")).
			Where(arel.Ref[*Room]("m", Memberships.UserID).Eq(u.ID), Rooms.Kind.Eq("direct"), participants.Eq(ids)).
			ForUpdate().LockOf("r")
		id, err := record.Pick(ctx, tx, Rooms.ID.SelectFrom(rooms))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Room{}, err
		}
		if err == nil {
			// A delete may have committed while we waited on the room lock.
			room, err := u.AccessibleRooms().Where(Rooms.ID.Eq(id)).First(ctx, tx)
			if err == nil {
				return room, nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return Room{}, err
			}
		}
		room, err := Rooms.Create(ctx, tx, Rooms.CreatorID.Set(u.ID), Rooms.Kind.Set("direct"), Rooms.Name.Set(""))
		if err != nil {
			return Room{}, err
		}
		return room, grant(ctx, tx, room.ID, ids, "everything")
	})
}
