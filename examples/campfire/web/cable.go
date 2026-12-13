package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/actioncable"
	"grail/examples/campfire/chat"
	"grail/record"
	"grail/web"
)

func sessionID(session chat.Session) actioncable.RemoteID {
	return actioncable.RemoteID(fmt.Sprintf("campfire/session/%d", session.ID))
}

func (a *app) connectCable(r *http.Request) (actioncable.Connection, error) {
	cookie, err := r.Cookie(web.HostCookieName(r, "session_token"))
	if err != nil {
		return actioncable.Connection{}, actioncable.ErrUnauthorized
	}
	session, err := chat.Resume(r.Context(), a.db, cookie.Value, device(r))
	if errors.Is(err, chat.ErrUnauthorized) {
		return actioncable.Connection{}, actioncable.ErrUnauthorized
	}
	if err != nil {
		return actioncable.Connection{}, err
	}
	remote, err := sessionID(session).Subscribe(r.Context(), a.remote)
	if err != nil {
		return actioncable.Connection{}, err
	}
	activeSession := func(ctx context.Context) error {
		active := chat.Users.Where(chat.Users.Status.Eq("active"))
		exists, err := chat.Sessions.Where(chat.Sessions.ID.Eq(session.ID), chat.Sessions.UserID.Eq(session.UserID), chat.Sessions.UserID.InQuery(chat.Users.ID.SelectFrom(active))).Exists(ctx, a.db)
		if err != nil {
			return err
		}
		if !exists {
			return actioncable.ErrUnauthorized
		}
		return nil
	}
	// Cover a sign-out between authenticating the cookie and capturing the stream head.
	if err := activeSession(r.Context()); err != nil {
		remote.Close()
		return actioncable.Connection{}, err
	}
	checked := time.Now()
	return actioncable.Connection{
		Remote: remote,
		Channels: map[string]actioncable.Subscribe{
			"RoomMessagesChannel":        a.roomSubscription(session, "messages"),
			"Turbo::StreamsChannel":      a.sidebar(session, activeSession),
			"RoomChannel":                a.roomSubscription(session, "room"),
			"PresenceChannel":            a.roomSubscription(session, "presence"),
			"TypingNotificationsChannel": a.roomSubscription(session, "typing"),
			"ReadRoomsChannel":           a.roomNotices(session, false),
			"UnreadRoomsChannel":         a.roomNotices(session, true),
		},
		Check: func(ctx context.Context) error {
			if time.Since(checked) < time.Minute {
				return nil
			}
			checked = time.Now()
			return activeSession(ctx)
		},
	}, nil
}

func (a *app) roomNotices(s chat.Session, unread bool) actioncable.Subscribe {
	return func(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
		topic, key := chat.ReadTopic(s.UserID), "room_id"
		if unread {
			topic, key = chat.UnreadTopic(s.UserID), "roomId"
		}
		sub, err := a.remote.Subscribe(ctx, topic)
		if err != nil {
			return actioncable.Channel{}, err
		}
		return actioncable.Channel{Close: sub.Close, Stream: func(ctx context.Context, send actioncable.Transmit) error {
			for {
				msg, err := sub.Next(ctx)
				if err != nil {
					return err
				}
				var notice chat.RoomNotice
				if err := json.Unmarshal(msg.Payload, &notice); err != nil {
					return err
				}
				visible, err := notice.Visible(ctx, a.db, s, unread)
				if err != nil {
					return err
				}
				if !visible {
					continue
				}
				if err := send(ctx, map[string]any{key: notice.RoomID, "at": notice.At}); err != nil {
					return err
				}
			}
		}}, nil
	}
}

func roomError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return actioncable.ErrReject
	}
	return err
}

func (a *app) roomSubscription(s chat.Session, kind string) actioncable.Subscribe {
	return func(ctx context.Context, params json.RawMessage) (actioncable.Channel, error) {
		room, err := a.roomNumber(kind, params)
		if err != nil {
			return actioncable.Channel{}, err
		}
		visit, err := s.Visit(ctx, a.db, room)
		if err != nil {
			return actioncable.Channel{}, roomError(err)
		}
		if kind == "messages" {
			return a.messageChannel(ctx, s, visit, room)
		}
		topics := []string{fmt.Sprintf("user:%d", s.UserID)}
		var update func(context.Context, actioncable.Transmit) error
		var actions map[string]actioncable.Action
		action := func(fn func(context.Context, record.Database) error) actioncable.Action {
			return func(ctx context.Context, _ json.RawMessage) (any, error) { return nil, roomError(fn(ctx, a.db)) }
		}
		switch kind {
		case "room":
			topics = append(topics, fmt.Sprintf("room:%d", room), fmt.Sprintf("rooms:%d", s.UserID))
			update = func(ctx context.Context, send actioncable.Transmit) error { return send(ctx, "refresh") }
		case "presence":
			actions = map[string]actioncable.Action{"present": action(visit.Present), "absent": action(visit.Leave), "refresh": action(visit.Refresh)}
		case "typing":
			topics = append(topics, visit.TypingTopic())
			actions = map[string]actioncable.Action{"start": action(visit.Typing), "stop": action(visit.Leave)}
			update = a.typingChanges(visit)
		}
		changes, stop := a.cable.Subscribe(topics...)
		channel := actioncable.Channel{Actions: actions, Close: func() {
			stop()
			if actions == nil {
				return
			}
			cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := visit.Leave(cleanup, a.db); err != nil {
				slog.Warn("room connection cleanup failed", "error", err)
			}
		}}
		check := func(ctx context.Context) error {
			allowed, err := visit.Allowed(ctx, a.db)
			if err != nil {
				return err
			}
			if !allowed {
				return actioncable.ErrReject
			}
			return nil
		}
		if kind == "presence" {
			if err := visit.Present(ctx, a.db); err != nil {
				return channel, roomError(err)
			}
		} else if err := check(ctx); err != nil {
			return channel, err
		}
		channel.Stream = func(ctx context.Context, send actioncable.Transmit) error {
			tick := time.NewTicker(20 * time.Second)
			defer tick.Stop()
			if update != nil {
				if err := update(ctx, send); err != nil {
					return err
				}
			}
			for {
				changed := false
				select {
				case <-ctx.Done():
					return nil
				case <-tick.C:
				case <-changes:
					changed = true
				}
				if err := check(ctx); err != nil {
					return err
				}
				if update == nil || (!changed && kind != "typing") {
					continue
				}
				if err := update(ctx, send); err != nil {
					return err
				}
			}
		}
		return channel, nil
	}
}

func (a *app) typingChanges(visit chat.Visit) func(context.Context, actioncable.Transmit) error {
	var previous map[int64]chat.Typist
	return func(ctx context.Context, send actioncable.Transmit) error {
		users, err := visit.Typists(ctx, a.db)
		if err != nil {
			return err
		}
		next := make(map[int64]chat.Typist, len(users))
		for _, u := range users {
			next[u.ID] = u
			if previous[u.ID] == u {
				continue
			}
			if err := send(ctx, map[string]any{"action": "start", "user": u}); err != nil {
				return err
			}
		}
		for id, u := range previous {
			if _, ok := next[id]; ok {
				continue
			}
			if err := send(ctx, map[string]any{"action": "stop", "user": u}); err != nil {
				return err
			}
		}
		previous = next
		return nil
	}
}
