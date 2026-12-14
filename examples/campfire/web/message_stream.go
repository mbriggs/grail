package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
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
	Images           emojiImages
}

func (c conversation) Article(m chat.Message) messageCard {
	return messageCard{Message: m, Anchor: m.ID == c.Anchor, Editable: m.ManagedBy(c.Viewer), Images: c.Images}
}

// Message content is shared only within the application that owns this DB.
// Tokens and per-viewer actions stay out of the broadcast.
type messageRenderer struct {
	db      record.DB
	cache   *cache.Memory[string]
	pending singleflight.Group
	mu      sync.Mutex
	waiting *visitBatch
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
		m, err := chat.Messages.Where(chat.Messages.RoomID.Eq(room), chat.Messages.ID.Eq(change.ID)).Preload(chat.Messages.Creator, chat.MessageBoosts()).First(ctx, r.db)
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
	return renderChange(ctx, r.db, change.Action, change.ID, message)
}

func renderChange(ctx context.Context, db record.DB, action string, id int64, message chat.Message) (string, error) {
	images, err := imagesFor(ctx, db, []chat.Message{message})
	if err != nil {
		return "", err
	}
	var out strings.Builder
	err = pages.ExecuteTemplate(&out, "messageChange", struct {
		Action string
		ID     int64
		Card   messageCard
	}{action, id, messageCard{Message: message, Images: images}})
	return out.String(), err
}

type visitBatch struct {
	visits  []chat.Visit
	done    chan struct{}
	allowed []bool
	err     error
}

// Collect concurrent checks without a timer. Detach before querying so a
// later request cannot inherit an authorization snapshot taken before it.
func (r *messageRenderer) enqueue(visit chat.Visit) (*visitBatch, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.waiting == nil {
		r.waiting = &visitBatch{done: make(chan struct{})}
		go r.checkVisits(r.waiting)
	}
	b := r.waiting
	i := len(b.visits)
	b.visits = append(b.visits, visit)
	if len(b.visits) == 64 {
		r.waiting = nil
	}
	return b, i
}

func (r *messageRenderer) checkVisits(b *visitBatch) {
	r.mu.Lock()
	if r.waiting == b {
		r.waiting = nil
	}
	r.mu.Unlock()
	defer close(b.done)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	b.allowed, b.err = chat.AllowedVisits(ctx, r.db, b.visits)
}

func (r *messageRenderer) check(ctx context.Context, visit chat.Visit) error {
	b, i := r.enqueue(visit)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.done:
		if b.err != nil {
			return b.err
		}
		if !b.allowed[i] {
			return actioncable.ErrReject
		}
		return ctx.Err()
	}
}

func (r *messageRenderer) delivery(ctx context.Context, room int64, event cable.Message, visit chat.Visit) (string, error) {
	html, err := r.render(room, event)
	if err != nil {
		return "", err
	}
	if err := r.check(ctx, visit); err != nil {
		return "", err
	}
	return html, nil
}

func (a *app) messageChannel(ctx context.Context, s chat.Session, visit chat.Visit, room int64) (actioncable.Channel, error) {
	roster, stop := a.cable.Subscribe(fmt.Sprintf("rooms:%d", s.UserID))
	sub, err := a.remote.Subscribe(ctx, fmt.Sprintf("messages:%d", room))
	if err != nil {
		stop()
		return actioncable.Channel{}, err
	}
	channel := actioncable.Channel{Close: func() { stop(); sub.Close() }}
	if err := a.changes.check(ctx, visit); err != nil {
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
			html, err := a.changes.delivery(ctx, room, event, visit)
			if err != nil {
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
			if err := a.changes.check(ctx, visit); err != nil {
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
