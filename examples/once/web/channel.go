package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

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
		"TypingNotificationsChannel": inRoom(connection.subscribeTyping),
		"PresenceChannel":            inRoom(connection.subscribePresence),
		"SidebarChannel":             connection.subscribeSidebar,
		"ImportsChannel":             connection.subscribeImports,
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
	return c.streamFrom(ctx, domain.Topic(room), c.roomAccess(room), textMessage)
}

func inRoom(subscribe func(context.Context, int64) (actioncable.Channel, error)) actioncable.Subscribe {
	return func(ctx context.Context, raw json.RawMessage) (actioncable.Channel, error) {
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
	if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
		return actioncable.ErrUnauthorized
	}
	if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
		return actioncable.ErrReject
	}
	return err
}

func (c applicationConnection) action(run func(context.Context, *sql.DB) error) actioncable.Action {
	return func(ctx context.Context, _ json.RawMessage) (any, error) {
		return nil, roomError(run(ctx, c.db))
	}
}

func (c applicationConnection) subscribePresence(ctx context.Context, room int64) (actioncable.Channel, error) {
	visit, err := domain.Enter(ctx, c.db, c.token, room)
	if err != nil {
		return actioncable.Channel{}, err
	}
	return actioncable.Channel{
		Actions: map[string]actioncable.Action{"present": c.action(visit.Present), "absent": c.action(visit.Absent), "refresh": c.action(visit.Refresh)},
		Close: func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			if err := visit.Leave(cleanup, c.db); err != nil {
				report.Send(cleanup, err, report.Options{Source: "campfire.presence"})
			}
		},
	}, nil
}

func (c applicationConnection) subscribeTyping(ctx context.Context, room int64) (actioncable.Channel, error) {
	ch, err := c.streamFrom(ctx, domain.TypingTopic(room), c.roomAccess(room), func(b []byte) any { return json.RawMessage(b) })
	if err != nil {
		return actioncable.Channel{}, err
	}
	notify := func(typing bool) actioncable.Action {
		return c.action(func(ctx context.Context, db *sql.DB) error {
			return domain.NotifyTyping(ctx, db, c.token, room, typing)
		})
	}
	ch.Actions = map[string]actioncable.Action{"start": notify(true), "stop": notify(false)}
	return ch, nil
}

func textMessage(b []byte) any { return string(b) }

func (c applicationConnection) roomAccess(room int64) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := c.check(ctx); err != nil {
			return err
		}
		ok, err := domain.Member(ctx, c.db, c.user, room)
		if err == nil && !ok {
			return actioncable.ErrReject
		}
		return err
	}
}

func (c applicationConnection) subscribeImports(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
	return c.streamFrom(ctx, domain.ImportTopic, c.adminAccess, textMessage)
}

func (c applicationConnection) adminAccess(ctx context.Context) error {
	viewer, err := domain.CurrentViewer(ctx, c.db, c.token)
	if err != nil {
		return roomError(err)
	}
	if viewer.UserID != c.user || !viewer.Administrator {
		return actioncable.ErrReject
	}
	return nil
}

// Authorize before confirmation and on each delivery. A committed
// event may outlive a session, administrator role or membership.
func (c applicationConnection) streamFrom(ctx context.Context, topic string, authorize func(context.Context) error, decode func([]byte) any) (actioncable.Channel, error) {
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
	return c.streamFrom(ctx, domain.DirectoryTopic(c.user), c.check, textMessage)
}
