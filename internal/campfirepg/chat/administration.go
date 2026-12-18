package chat

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

var ErrRoom = errors.New("enter a room name and select valid members")

func (a Account) CanCreateRooms(u User) bool {
	return !a.RestrictRoomCreationToAdministrators || u.Administrator()
}

func (r Room) ManagedBy(u User) bool {
	return r.Kind != "direct" && (u.Administrator() || r.CreatorID == u.ID)
}

func activeActor(ctx context.Context, tx pgx.Tx, id int64) (User, error) {
	return Users.Where(Users.ID.Eq(id), Users.Status.Eq("active")).ForShare().First(ctx, tx)
}

// Lock the room before checking membership. A competing revision may have
// revoked the caller while this transaction waited for the room.
func managedRoom(ctx context.Context, tx pgx.Tx, u User, id int64, direct bool) (Room, error) {
	room, err := Rooms.Where(Rooms.ID.Eq(id)).ForUpdate().First(ctx, tx)
	if err != nil {
		return Room{}, err
	}
	if (room.Kind == "direct") != direct {
		return Room{}, pgx.ErrNoRows
	}
	if _, err := Memberships.Where(Memberships.RoomID.Eq(id), Memberships.UserID.Eq(u.ID)).First(ctx, tx); err != nil {
		return Room{}, err
	}
	if !direct && !room.ManagedBy(u) {
		return Room{}, ErrForbidden
	}
	return room, nil
}

type SharedRoom struct {
	Name, Kind string
	Members    []int64
}

func (s SharedRoom) Validate() model.Errors[Room] {
	var errs model.Errors[Room]
	errs.Require(Rooms.Name, s.Name, "Enter a room name.")
	if !validText(s.Name) {
		errs.Add(Rooms.Name, "Room name is invalid.")
	}
	switch s.Kind {
	case "closed":
		if len(s.Members) == 0 {
			errs.AddBase("members", "Choose at least one member.")
		}
	case "open":
	default:
		errs.AddBase("kind", "Choose an open or closed room.")
	}
	return errs
}

// Save creates a shared room when id is zero. Signup holds FOR SHARE on
// the same account, so signup and opening a room cannot miss each other.
func (s SharedRoom) Save(ctx context.Context, db record.DB, actor User, id int64) (Room, error) {
	return record.Transaction(ctx, db, func(tx pgx.Tx) (Room, error) {
		account, err := Accounts.ForUpdate().Sole(ctx, tx)
		if err != nil {
			return Room{}, err
		}
		u, err := activeActor(ctx, tx, actor.ID)
		if err != nil {
			return Room{}, err
		}
		if id == 0 && !account.CanCreateRooms(u) {
			return Room{}, ErrForbidden
		}
		proposal := Rooms.New()
		if id == 0 {
			proposal.CreatorID = u.ID
		} else {
			proposal, err = managedRoom(ctx, tx, u, id, false)
			if err != nil {
				return Room{}, err
			}
		}
		if err := s.Validate().Err(); err != nil {
			return Room{}, err
		}
		wasOpen := id != 0 && proposal.Kind == "open"
		proposal.Name, proposal.Kind = strings.TrimSpace(s.Name), s.Kind
		room, err := Rooms.Save(ctx, tx, proposal)
		if err != nil {
			return Room{}, err
		}
		if room.Kind == "open" {
			if !wasOpen {
				members := Users.Where(Users.Status.Eq("active")).Query().Project(arel.Bind[*User](room.ID), Users.ID)
				grant := arel.Insert[*Membership]("public", "memberships").FromSelect(members, Memberships.RoomID, Memberships.UserID).OnConflict(Memberships.RoomID, Memberships.UserID)
				_, err = record.Exec(ctx, tx, grant)
			}
			return room, err
		}
		ids := slices.Clone(s.Members)
		slices.Sort(ids)
		ids = slices.Compact(ids)
		if err = grant(ctx, tx, room.ID, ids, "mentions"); err != nil {
			return Room{}, err
		}
		removed := Memberships.Where(Memberships.RoomID.Eq(room.ID), arel.EqAny(Memberships.UserID, ids).Not())
		_, err = removed.DeleteAll(ctx, tx)
		return room, err
	})
}

func grant(ctx context.Context, tx pgx.Tx, id int64, ids []int64, involvement string) error {
	if len(ids) == 0 {
		return ErrRoom
	}
	// Both callers pass distinct IDs. Count active users in the insert's
	// snapshot, including conflicts that preserve existing preferences.
	active := Users.Where(Users.Status.Eq("active"), arel.EqAny(Users.ID, ids)).Query().Project(Users.ID)
	selected := arel.From[*User]("", "selected")
	insert := arel.Insert[*Membership]("public", "memberships").
		FromSelect(selected.Project(arel.Bind[*User](id), Users.ID, arel.Bind[*User](involvement)),
			Memberships.RoomID, Memberships.UserID, Memberships.Involvement).
		OnConflict(Memberships.RoomID, Memberships.UserID)
	query := selected.With(arel.Named("selected", active), arel.Write("granted", insert))
	n, err := record.Pick(ctx, tx, arel.Count[*User]().SelectFrom(query))
	if err == nil && n != int64(len(ids)) {
		return ErrRoom
	}
	return err
}

const roomCleanup job.Queue[int64] = "campfire.destroy_room"

func RemoveRoom(ctx context.Context, db record.DB, actor User, id int64, direct bool) error {
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		if !direct {
			if _, err := Accounts.ForUpdate().Sole(ctx, tx); err != nil {
				return err
			}
		}
		u, err := activeActor(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		room, err := managedRoom(ctx, tx, u, id, direct)
		if err != nil {
			return err
		}
		if room.Kind == "open" {
			if _, err := Rooms.Update(ctx, tx, id, Rooms.Kind.Set("closed")); err != nil {
				return err
			}
		}
		if _, err := Memberships.Where(Memberships.RoomID.Eq(id)).DeleteAll(ctx, tx); err != nil {
			return err
		}
		return roomCleanup.Enqueue(ctx, tx, id)
	})
}

func DestroyOneRoom(ctx context.Context, db record.DB) (bool, error) {
	return roomCleanup.WorkOneTx(ctx, db, destroyRoom)
}

func RoomCleanupHandler() job.Handler {
	return job.Runner[int64]{Queue: roomCleanup}.HandleTx(destroyRoom)
}

func destroyRoom(ctx context.Context, tx pgx.Tx, _ int64, id int64) error {
	// Wait for membership inserts holding a foreign-key share lock. The
	// DELETE needs a new Read Committed snapshot after that wait.
	_, err := record.Pick(ctx, tx, Rooms.ID.SelectFrom(Rooms.Where(Rooms.ID.Eq(id)).ForUpdate()))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM rooms WHERE id=$1 AND NOT EXISTS (SELECT FROM memberships WHERE room_id=$1)`, id)
	return err
}
