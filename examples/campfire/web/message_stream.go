package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/singleflight"
	"grail/actioncable"
	"grail/cable"
	"grail/cache"
	"grail/examples/campfire/chat"
	"grail/record"
)

type messageCard struct {
	chat.Message
	Anchor, Editable bool
}

func article(m chat.Message, viewer chat.User, anchor int64) messageCard {
	return messageCard{Message: m, Anchor: m.ID == anchor, Editable: m.ManagedBy(viewer)}
}

// Message content is shared only within the application that owns this DB.
// Tokens and per-viewer actions stay out of the broadcast.
type messageRenderer struct {
	db      record.DB
	cache   *cache.Memory[string]
	pending singleflight.Group
}

func (r *messageRenderer) render(room int64, event cable.Message) (string, error) {
	key := fmt.Sprintf("%d/%d", room, event.Position)
	value, err, _ := r.pending.Do(key, func() (any, error) {
		if html, ok := r.cache.Get(key); ok {
			return html, nil
		}
		// One socket leaving cannot cancel a render needed by its peers.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		html, err := r.fragment(ctx, room, event.Payload)
		if err == nil {
			r.cache.Set(key, html, 5*time.Second)
		}
		return html, err
	})
	if err != nil {
		return "", err
	}
	return value.(string), nil
}

func (r *messageRenderer) fragment(ctx context.Context, room int64, payload []byte) (string, error) {
	var change struct {
		Action string
		ID     int64
	}
	if err := json.Unmarshal(payload, &change); err != nil {
		return "", err
	}
	if change.ID <= 0 {
		return "", errors.New("invalid message id")
	}
	var message chat.Message
	switch change.Action {
	case "refresh":
		return refreshStream, nil
	case "remove":
	case "append", "replace":
		m, err := chat.Messages.Where(chat.Messages.RoomID.Eq(room), chat.Messages.ID.Eq(change.ID)).Preload(chat.Messages.Creator).First(ctx, r.db)
		if errors.Is(err, pgx.ErrNoRows) {
			// A later committed deletion can overtake this read.
			change.Action = "remove"
			break
		}
		if err != nil {
			return "", err
		}
		message = m
	default:
		return "", errors.New("invalid message action")
	}
	return renderChange(change.Action, change.ID, message)
}

func renderChange(action string, id int64, message chat.Message) (string, error) {
	var out strings.Builder
	err := pages.ExecuteTemplate(&out, "messageChange", struct {
		Action string
		ID     int64
		Card   messageCard
	}{action, id, messageCard{Message: message}})
	return out.String(), err
}

func (a *app) messageChannel(ctx context.Context, s chat.Session, visit chat.Visit, room int64) (actioncable.Channel, error) {
	roster, stop := a.cable.Subscribe(fmt.Sprintf("rooms:%d", s.UserID))
	sub, err := a.remote.Subscribe(ctx, fmt.Sprintf("messages:%d", room))
	if err != nil {
		stop()
		return actioncable.Channel{}, err
	}
	channel := actioncable.Channel{Close: func() { stop(); sub.Close() }}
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
	if err := check(ctx); err != nil {
		return channel, err
	}
	messages := func(ctx context.Context, send actioncable.Transmit) error {
		// Refresh once to cover the gap between page render and subscription.
		if err := send(ctx, refreshStream); err != nil {
			return err
		}
		for {
			event, err := sub.Next(ctx)
			if err != nil {
				return err
			}
			html, err := a.changes.render(room, event)
			if err != nil {
				return err
			}
			if err := check(ctx); err != nil {
				return err
			}
			if err := send(ctx, html); err != nil {
				return err
			}
		}
	}
	memberships := func(ctx context.Context, send actioncable.Transmit) error {
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			changed := false
			select {
			case <-ctx.Done():
				return nil
			case <-roster:
				changed = true
			case <-tick.C:
			}
			if err := check(ctx); err != nil {
				return err
			}
			if !changed {
				continue
			}
			if err := send(ctx, refreshStream); err != nil {
				return err
			}
		}
	}
	channel.Stream = actioncable.Streams(messages, memberships)
	return channel, nil
}
