package domain

import (
	"context"
	"database/sql"
	"slices"

	"github.com/mbriggs/grail/record/sqlite"
)

type Involvement struct {
	RoomID int64
	Mode   string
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

func RoomInvolvement(ctx context.Context, db sqlite.DB, user, room int64) (Involvement, error) {
	i := Involvement{RoomID: room}
	err := sqlite.ScanRow(ctx, db, "SELECT m.involvement,r.type='Rooms::Direct'"+roomAccess+" AND r.id=?", []any{user, room}, &i.Mode, &i.Direct)
	return i, err
}

func ChangeInvolvement(ctx context.Context, db *sql.DB, user, room int64, mode string) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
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
		member, err := Memberships.Update(ctx, tx, room, user, Memberships.Involvement.Set(mode))
		if err != nil {
			return err
		}
		if !old.Direct && (mode == "invisible" || old.Mode == "invisible") {
			return refreshDirectories(ctx, tx, nil, []Membership{member})
		}
		return nil
	})
}
