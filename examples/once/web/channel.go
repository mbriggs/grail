package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
)

type roomStreams struct {
	db       *sql.DB
	names    *signed.Verifier[int64]
	listener *cable.Listener
}

func (s roomStreams) connect(r *http.Request) (actioncable.Connection, error) {
	token := sessionToken(r)
	user, err := domain.Resume(r.Context(), s.db, token)
	if errors.Is(err, domain.ErrUnauthorized) {
		return actioncable.Connection{}, actioncable.ErrUnauthorized
	}
	if err != nil {
		return actioncable.Connection{}, err
	}
	connection := applicationConnection{s, token, user}
	remote, err := domain.RemoteUser(user).Subscribe(r.Context(), s.listener)
	if err != nil {
		return actioncable.Connection{}, err
	}
	if err := connection.check(r.Context()); err != nil {
		remote.Close()
		return actioncable.Connection{}, err
	}
	return actioncable.Connection{Remote: remote, Check: connection.check, Channels: map[string]actioncable.Subscribe{
		"RoomMessagesChannel":        connection.subscribeRoom,
		"TypingNotificationsChannel": connection.subscribeTyping,
		"SidebarChannel":             connection.subscribeSidebar,
	}}, nil
}

type applicationConnection struct {
	roomStreams
	token string
	user  int64
}

func (c applicationConnection) check(ctx context.Context) error {
	id, err := domain.Resume(ctx, c.db, c.token)
	if errors.Is(err, domain.ErrUnauthorized) || err == nil && id != c.user {
		return actioncable.ErrUnauthorized
	}
	return err
}

func (c applicationConnection) subscribeRoom(ctx context.Context, raw json.RawMessage) (actioncable.Channel, error) {
	var params struct {
		Name string `json:"signed_stream_name"`
	}
	if json.Unmarshal(raw, &params) != nil {
		return actioncable.Channel{}, actioncable.ErrReject
	}
	room, err := c.names.Verify(params.Name)
	if err != nil {
		return actioncable.Channel{}, actioncable.ErrReject
	}
	return c.streamFrom(ctx, domain.Topic(room), room, textMessage)
}

func (c applicationConnection) subscribeTyping(ctx context.Context, raw json.RawMessage) (actioncable.Channel, error) {
	var params struct {
		Room int64 `json:"room_id"`
	}
	if json.Unmarshal(raw, &params) != nil || params.Room <= 0 {
		return actioncable.Channel{}, actioncable.ErrReject
	}
	ch, err := c.streamFrom(ctx, domain.TypingTopic(params.Room), params.Room, func(b []byte) any { return json.RawMessage(b) })
	if err != nil {
		return actioncable.Channel{}, err
	}
	notify := func(typing bool) actioncable.Action {
		return func(ctx context.Context, _ json.RawMessage) (any, error) {
			err := domain.NotifyTyping(ctx, c.db, c.token, params.Room, typing)
			if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
				return nil, actioncable.ErrUnauthorized
			}
			if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
				return nil, actioncable.ErrReject
			}
			return nil, err
		}
	}
	ch.Actions = map[string]actioncable.Action{"start": notify(true), "stop": notify(false)}
	return ch, nil
}

func textMessage(b []byte) any { return string(b) }

// streamFrom subscribes before confirmation. Recheck access on delivery
// because a committed event may outlive the session or room membership.
func (c applicationConnection) streamFrom(ctx context.Context, topic string, room int64, decode func([]byte) any) (actioncable.Channel, error) {
	authorize := func(ctx context.Context) error {
		if err := c.check(ctx); err != nil {
			return err
		}
		if room != 0 {
			ok, err := domain.Member(ctx, c.db, c.user, room)
			if err == nil && !ok {
				return actioncable.ErrReject
			}
			return err
		}
		return nil
	}
	if err := authorize(ctx); err != nil {
		return actioncable.Channel{}, err
	}
	return actioncable.StreamFrom(ctx, c.listener, topic, func(ctx context.Context, payload []byte) (any, error) {
		if err := authorize(ctx); err != nil {
			return nil, err
		}
		return decode(payload), nil
	})
}

// The client never selects the user whose room list it observes.
func (c applicationConnection) subscribeSidebar(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
	return c.streamFrom(ctx, domain.DirectoryTopic(c.user), 0, textMessage)
}
