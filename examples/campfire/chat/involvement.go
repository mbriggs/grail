package chat

import (
	"context"
	"slices"

	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
)

type Involvement struct {
	Mode   string
	RoomID int64
	Direct bool
}

func (i Involvement) modes() []string {
	if i.Direct {
		return []string{"everything", "nothing"}
	}
	return []string{"mentions", "everything", "nothing", "invisible"}
}

func (i Involvement) Next() string {
	modes := i.modes()
	return modes[(slices.Index(modes, i.Mode)+1)%len(modes)]
}

func RoomInvolvement(ctx context.Context, db record.DB, user, room int64) (Involvement, error) {
	return readInvolvement(ctx, db, user, room)
}

func ChangeInvolvement(ctx context.Context, store events.Store, user, room int64, mode string) error {
	return store.DB.Transaction(ctx, func(tx record.Tx) error {
		old, err := RoomInvolvement(ctx, tx, user, room)
		if err != nil {
			return err
		}
		if !slices.Contains(old.modes(), mode) {
			return ErrRoomInput
		}
		if old.Mode == mode {
			return nil
		}
		_, err = Memberships.Update(ctx, tx, room, user, Memberships.Involvement.Set(mode))
		if err != nil {
			return err
		}
		if !old.Direct && (mode == "invisible" || old.Mode == "invisible") {
			return refreshDirectories(ctx, store.In(tx).Log(), nil, []int64{user})
		}
		return nil
	})
}
