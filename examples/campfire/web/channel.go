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
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
)

type roomStreams struct {
	db       *sql.DB
	names    *signed.Verifier[int64]
	listener *cable.Listener
}

func (s roomStreams) connect(r *http.Request) (actioncable.Connection, error) {
	token := sessionCookie.Token(r)
	user, err := accounts.Resume(r.Context(), s.db, token)
	if errors.Is(err, accounts.ErrUnauthorized) {
		return actioncable.Connection{}, actioncable.ErrUnauthorized
	}
	if err != nil {
		return actioncable.Connection{}, err
	}
	connection := applicationConnection{s, token, user}
	remote, err := accounts.RemoteUser(user).Subscribe(r.Context(), s.listener)
	if err != nil {
		return actioncable.Connection{}, err
	}
	if err := connection.check(r.Context()); err != nil {
		remote.Close()
		return actioncable.Connection{}, err
	}
	return actioncable.Connection{Remote: remote, Check: connection.check, CheckInterval: time.Minute, Channels: map[string]actioncable.Subscribe{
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
	id, err := accounts.Resume(ctx, c.db, c.token)
	if errors.Is(err, accounts.ErrUnauthorized) || err == nil && id != c.user {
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
	session := c.roomSession(room)
	return actioncable.Forward[string](ctx, c.listener, chat.Topic(room), c.roomAccess(session))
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
	if report.IsOnly(err, accounts.ErrUnauthorized) {
		return actioncable.ErrUnauthorized
	}
	if report.IsOnly(err, sql.ErrNoRows) {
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
	visit, err := chat.Enter(ctx, c.db, c.token, room)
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
	session := c.roomSession(room)
	ch, err := actioncable.Forward[json.RawMessage](ctx, c.listener, chat.TypingTopic(room), c.roomAccess(session))
	if err != nil {
		return actioncable.Channel{}, err
	}
	notify := func(typing bool) actioncable.Action {
		return c.action(func(ctx context.Context, db *sql.DB) error {
			return chat.NotifyTyping(ctx, db, session, typing)
		})
	}
	ch.Actions = map[string]actioncable.Action{"start": notify(true), "stop": notify(false)}
	return ch, nil
}

func (c applicationConnection) roomSession(room int64) *accounts.RoomSession {
	return &accounts.RoomSession{Token: c.token, UserID: c.user, RoomID: room}
}

func (c applicationConnection) roomAccess(session *accounts.RoomSession) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := session.Member(ctx, c.db)
		return roomError(err)
	}
}

func (c applicationConnection) subscribeImports(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
	return actioncable.Forward[string](ctx, c.listener, chat.ImportTopic, c.adminAccess)
}

func (c applicationConnection) adminAccess(ctx context.Context) error {
	viewer, err := accounts.CurrentViewer(ctx, c.db, c.token)
	if err != nil {
		return roomError(err)
	}
	if viewer.UserID != c.user || !viewer.Administrator {
		return actioncable.ErrReject
	}
	return nil
}

// The client never selects the user whose room list it observes.
func (c applicationConnection) subscribeSidebar(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
	return actioncable.Forward[string](ctx, c.listener, chat.DirectoryTopic(c.user), c.check)
}
