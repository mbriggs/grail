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
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

func sessionID(id int64) actioncable.RemoteID {
	return actioncable.RemoteID(fmt.Sprintf("campfire/session/%d", id))
}

// One per authenticated socket. Only the serial heartbeat updates checked.
// Subscription producers can recheck the immutable identity concurrently.
type applicationConnection struct {
	*app
	session chat.Session
	checked time.Time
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
	remote, err := sessionID(session.ID).Subscribe(r.Context(), a.remote)
	if err != nil {
		return actioncable.Connection{}, err
	}
	c := &applicationConnection{app: a, session: session}
	// Cover a sign-out between authenticating the cookie and capturing the stream head.
	if err := c.activeSession(r.Context()); err != nil {
		remote.Close()
		return actioncable.Connection{}, err
	}
	c.checked = time.Now()
	return actioncable.Connection{
		Remote: remote,
		Channels: map[string]actioncable.Subscribe{
			"RoomMessagesChannel":        c.roomSubscription("messages"),
			"Turbo::StreamsChannel":      c.sidebar,
			"RoomChannel":                c.roomSubscription("room"),
			"PresenceChannel":            c.roomSubscription("presence"),
			"TypingNotificationsChannel": c.roomSubscription("typing"),
			"ReadRoomsChannel":           c.roomNotices(false),
			"UnreadRoomsChannel":         c.roomNotices(true),
		},
		Check: c.check,
	}, nil
}

func (c *applicationConnection) check(ctx context.Context) error {
	if time.Since(c.checked) < time.Minute {
		return nil
	}
	c.checked = time.Now()
	return c.activeSession(ctx)
}

func (c *applicationConnection) activeSession(ctx context.Context) error {
	session := c.session
	active := chat.Users.Where(chat.Users.Status.Eq("active"))
	exists, err := chat.Sessions.Where(chat.Sessions.ID.Eq(session.ID), chat.Sessions.UserID.Eq(session.UserID), chat.Sessions.UserID.InQuery(chat.Users.ID.SelectFrom(active))).Exists(ctx, c.db)
	if err != nil {
		return err
	}
	if !exists {
		return actioncable.ErrUnauthorized
	}
	return nil
}

func (c *applicationConnection) roomNotices(unread bool) actioncable.Subscribe {
	return func(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
		s := c.session
		topic, key := chat.ReadTopic(s.UserID), "room_id"
		if unread {
			topic, key = chat.UnreadTopic(s.UserID), "roomId"
		}
		sub, err := c.remote.Subscribe(ctx, topic)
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
				visible, alert, err := notice.Delivery(ctx, c.db, s, unread, c.links)
				if err != nil {
					return err
				}
				if !visible {
					continue
				}
				activity := map[string]any{key: notice.RoomID, "at": notice.At}
				if alert {
					activity["alert"] = true
				}
				if err := send(ctx, activity); err != nil {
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

// Each identifier gets its own visit, including subscriptions on one socket.
type roomChannel struct {
	*applicationConnection
	room  int64
	visit chat.Visit
}

func (c *applicationConnection) roomSubscription(kind string) actioncable.Subscribe {
	return func(ctx context.Context, params json.RawMessage) (actioncable.Channel, error) {
		room, err := c.roomNumber(kind, params)
		if err != nil {
			return actioncable.Channel{}, err
		}
		visit, err := c.session.Visit(ctx, c.db, room)
		if err != nil {
			return actioncable.Channel{}, roomError(err)
		}
		ch := &roomChannel{c, room, visit}
		if kind == "messages" {
			return ch.messages(ctx)
		}
		return ch.watch(ctx, kind)
	}
}

func (ch *roomChannel) checkVisit(ctx context.Context) error {
	allowed, err := ch.visit.Allowed(ctx, ch.db)
	if err != nil {
		return err
	}
	if !allowed {
		return actioncable.ErrReject
	}
	return nil
}

func (ch *roomChannel) watch(ctx context.Context, kind string) (actioncable.Channel, error) {
	visit := ch.visit
	topics := []string{fmt.Sprintf("user:%d", ch.session.UserID)}
	var update, periodic actioncable.Stream
	var actions map[string]actioncable.Action
	action := func(fn func(context.Context, record.DB) error) actioncable.Action {
		return func(ctx context.Context, _ json.RawMessage) (any, error) { return nil, roomError(fn(ctx, ch.db)) }
	}
	switch kind {
	case "room":
		topics = append(topics, fmt.Sprintf("room:%d", ch.room), fmt.Sprintf("rooms:%d", ch.session.UserID))
		update = func(ctx context.Context, send actioncable.Transmit) error { return send(ctx, "refresh") }
	case "presence":
		actions = map[string]actioncable.Action{"present": action(visit.Present), "absent": action(visit.Leave), "refresh": action(visit.Refresh)}
	case "typing":
		topics = append(topics, visit.TypingTopic())
		actions = map[string]actioncable.Action{"start": action(visit.Typing), "stop": action(visit.Leave)}
		update = ch.typingChanges()
		periodic = update
	}
	changes, stop := ch.cable.Subscribe(topics...)
	channel := actioncable.Channel{Actions: actions, Close: func() {
		stop()
		if actions == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := visit.Leave(cleanup, ch.db); err != nil {
			slog.Warn("room connection cleanup failed", "error", err)
		}
	}}
	if kind == "presence" {
		if err := visit.Present(ctx, ch.db); err != nil {
			return channel, roomError(err)
		}
	} else if err := ch.checkVisit(ctx); err != nil {
		return channel, err
	}
	listen := watchVisit(changes, ch.checkVisit, update, periodic)
	channel.Stream = func(ctx context.Context, send actioncable.Transmit) error {
		if update != nil {
			if err := update(ctx, send); err != nil {
				return err
			}
		}
		return listen(ctx, send)
	}
	return channel, nil
}

// Check membership even when the listener misses a notification. Only
// typing needs an update on quiet ticks to expire inactive typists.
func watchVisit(changes <-chan struct{}, check func(context.Context) error, onChange, onTick actioncable.Stream) actioncable.Stream {
	return func(ctx context.Context, send actioncable.Transmit) error {
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			var update actioncable.Stream
			select {
			case <-ctx.Done():
				return nil
			case <-tick.C:
				update = onTick
			case <-changes:
				update = onChange
			}
			if err := check(ctx); err != nil {
				return err
			}
			if update != nil {
				if err := update(ctx, send); err != nil {
					return err
				}
			}
		}
	}
}

func (ch *roomChannel) typingChanges() actioncable.Stream {
	var previous map[int64]chat.Typist
	return func(ctx context.Context, send actioncable.Transmit) error {
		users, err := ch.visit.Typists(ctx, ch.db)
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
