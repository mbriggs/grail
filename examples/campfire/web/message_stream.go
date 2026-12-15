package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
	"golang.org/x/sync/singleflight"
)

// Message content is shared only within the application that owns this DB.
// Tokens and per-viewer actions stay out of the broadcast.
type messageRenderer struct {
	db      record.DB
	links   *signed.Verifier[string]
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
		out, err := r.fragment(ctx, room, event.Payload)
		if html, ok := out.(string); ok && err == nil {
			r.cache.Set(key, html, 5*time.Second)
		}
		return out, err
	})
	if err != nil {
		return "", err
	}
	if pending, ok := value.(inlineChange); ok {
		// Share the raw message load only. Each recipient resolves current
		// membership after leaving the shared render, including on replay.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return renderChange(ctx, messageViews.Snapshot(), r.db, r.links, pending.action, pending.message.ID, pending.message)
	}
	return value.(string), nil
}

type inlineChange struct {
	action  string
	message chat.Message
}

func (r *messageRenderer) fragment(ctx context.Context, room int64, payload []byte) (any, error) {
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
		if hasSlots(m) {
			return inlineChange{change.Action, m}, nil
		}
		message = m
	default:
		return "", errors.New("invalid message action")
	}
	return renderChange(ctx, messageViews.Snapshot(), r.db, r.links, change.Action, change.ID, message)
}

func renderChange(ctx context.Context, snapshot *web.ViewSnapshot, db record.DB, links *signed.Verifier[string], action string, id int64, message chat.Message) (string, error) {
	p := conversation{Messages: []chat.Message{message}}
	if err := p.prepareBodies(ctx, db, links); err != nil {
		return "", err
	}

	change := messageChange{Action: action, Target: "message-" + strconv.FormatInt(id, 10)}
	if action == "append" {
		change.Target = "timeline"
	}
	if action != "remove" {
		var err error
		change.Article, err = p.article(snapshot, message, false, false)
		if err != nil {
			return "", err
		}
	}
	body, err := changeView.Render(snapshot, ApplicationHelper{}, change)
	return string(body), err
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

func (ch *roomChannel) messages(ctx context.Context) (actioncable.Channel, error) {
	room, visit := ch.room, ch.visit
	roster, stop := ch.cable.Subscribe(fmt.Sprintf("rooms:%d", ch.session.UserID))
	sub, err := ch.remote.Subscribe(ctx, fmt.Sprintf("messages:%d", room))
	if err != nil {
		stop()
		return actioncable.Channel{}, err
	}
	channel := actioncable.Channel{Close: func() { stop(); sub.Close() }}
	check := func(ctx context.Context) error { return ch.changes.check(ctx, visit) }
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
			html, err := ch.changes.delivery(ctx, room, event, visit)
			if err != nil {
				return err
			}
			if err := send(ctx, html); err != nil {
				return err
			}
		}
	}
	refresh := func(ctx context.Context, send actioncable.Transmit) error { return send(ctx, refreshStream) }
	channel.Stream = actioncable.Streams(messages, watchVisit(roster, check, refresh, nil))
	return channel, nil
}
