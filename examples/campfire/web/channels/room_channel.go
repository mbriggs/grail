package channels

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

func inRoom(subscribe func(context.Context, int64) (actioncable.Channel, error)) actioncable.Subscribe {
	return func(ctx context.Context, raw jsontext.Value) (actioncable.Channel, error) {
		var params struct {
			Room int64 `json:"room_id"`
		}
		if json.Unmarshal(raw, &params) != nil || params.Room <= 0 {
			return actioncable.Channel{}, actioncable.ErrReject
		}
		ch, err := subscribe(ctx, params.Room)
		return ch, roomError(err)
	}
}

func roomError(err error) error {
	if report.IsOnly(err, accounts.ErrUnauthorized) {
		return actioncable.ErrUnauthorized
	}
	if report.IsOnly(err, sql.ErrNoRows) {
		return actioncable.ErrReject
	}
	return err
}

func (c connection) action(run func(context.Context, *sql.DB) error) actioncable.Action {
	return func(ctx context.Context, _ jsontext.Value) (any, error) {
		return nil, roomError(run(ctx, c.db))
	}
}

func (c connection) roomSession(room int64) *accounts.RoomSession {
	return &accounts.RoomSession{Token: c.token, UserID: c.user, RoomID: room}
}

func (c connection) roomAccess(session *accounts.RoomSession) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := session.Member(ctx, sqlite.Wrap(c.db))
		return roomError(err)
	}
}
