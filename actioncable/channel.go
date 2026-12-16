package actioncable

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"runtime/debug"
	"strings"

	"golang.org/x/sync/errgroup"
)

// Subscribe receives the complete identifier object. Return after registering
// any event sources so the client can rely on confirmation as a barrier.
type Subscribe func(context.Context, json.RawMessage) (Channel, error)

// Action receives the complete decoded data object, including "action".
// A non-nil result is sent to this subscription only.
type Action func(context.Context, json.RawMessage) (any, error)

// Replies is a finite sequence of messages returned by a successful Action.
// Each element is sent in order to the invoking subscription. Ordinary
// slices remain one JSON message. Use Stream for long-running producers.
type Replies []any

// Transmit waits for the serial writer to write one JSON value.
// Success does not confirm receipt by the client.
// Pass the producer context so revocation interrupts a waiting send.
type Transmit func(context.Context, any) error

// Stream produces messages until the source ends or ctx is canceled.
type Stream func(context.Context, Transmit) error

var errCallbackPanic = errors.New("actioncable: callback panicked")

func callbackPanic() error {
	// Panic values may contain private application data.
	slog.Error(errCallbackPanic.Error(), "stack", string(debug.Stack()))
	return errCallbackPanic
}

// Streams runs independent producers on one subscription. Each source keeps
// its own order. An error cancels its siblings before channel cleanup runs.
// Returning nil ends only that producer.
func Streams(sources ...Stream) Stream {
	return func(ctx context.Context, send Transmit) error {
		group, ctx := errgroup.WithContext(ctx)
		results := make([]error, len(sources))
		for i, source := range sources {
			group.Go(func() (err error) {
				defer func() {
					if recover() != nil {
						err = callbackPanic()
					}
					results[i] = err
				}()
				return source(ctx, send)
			})
		}
		first := group.Wait()
		// The first failure stops producers, but a connection-wide denial
		// during cleanup takes priority over a single rejected subscription.
		for _, err := range results {
			if errors.Is(err, ErrUnauthorized) || errors.Is(err, errCallbackPanic) {
				return err
			}
		}
		return first
	}
}

// Channel belongs to one identifier. Actions execute in command order.
// Stream runs concurrently after confirmation and must honor cancellation.
// Close runs once after the stream stops, including on rejection.
type Channel struct {
	Actions map[string]Action
	Stream  Stream
	Close   func()
}

type subscription struct {
	id      string
	channel Channel
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
}

type event struct {
	sub     *subscription
	data    json.RawMessage
	written chan error
	err     error
}

func (c *session) execute(conn Connection, cmd command) error {
	sub := c.subs[cmd.Identifier]
	switch cmd.Command {
	case "subscribe":
		if sub != nil {
			return nil
		}
		var params struct {
			Channel string `json:"channel"`
		}
		raw := json.RawMessage(cmd.Identifier)
		if json.Unmarshal(raw, &params) != nil {
			return c.reject(cmd.Identifier)
		}
		handler := conn.Channels[params.Channel]
		if handler == nil || len(c.subs) >= c.max {
			return c.reject(cmd.Identifier)
		}
		ctx, cancel := context.WithCancel(c.ctx)
		sub = &subscription{id: cmd.Identifier, ctx: ctx, cancel: cancel}
		c.subs[sub.id] = sub
		channel, err := handler(ctx, raw)
		sub.channel = channel
		if err != nil {
			return c.failed(sub, err)
		}
		if err := c.write(map[string]string{"type": "confirm_subscription", "identifier": sub.id}); err != nil {
			return err
		}
		if channel.Stream != nil {
			sub.done = make(chan struct{})
			go sub.run(c.events)
		}
	case "unsubscribe":
		if sub != nil {
			return c.remove(sub)
		}
	case "message":
		if sub == nil {
			return nil
		}
		var params struct {
			Action string `json:"action"`
		}
		raw := json.RawMessage(cmd.Data)
		if json.Unmarshal(raw, &params) != nil || strings.TrimSpace(cmd.Data) == "null" {
			return errInvalid
		}
		if strings.TrimSpace(params.Action) == "" {
			params.Action = "receive"
		}
		action := sub.channel.Actions[params.Action]
		if action == nil {
			return nil
		}
		reply, err := action(sub.ctx, raw)
		if err != nil {
			return c.failed(sub, err)
		}
		return c.respond(sub, reply)
	default:
		return errInvalid
	}
	return nil
}

func (c *session) respond(sub *subscription, reply any) error {
	if reply == nil {
		return nil
	}
	replies, ok := reply.(Replies)
	if !ok {
		return c.message(sub, reply)
	}
	for _, value := range replies {
		if cause := context.Cause(sub.ctx); cause != nil {
			return cause
		}
		if err := c.message(sub, value); err != nil {
			return err
		}
	}
	return nil
}

func (c *session) remove(sub *subscription) (err error) {
	delete(c.subs, sub.id)
	sub.cancel()
	if sub.done != nil {
		<-sub.done
	}
	if sub.channel.Close != nil {
		defer func() {
			if recover() != nil {
				err = callbackPanic()
			}
		}()
		sub.channel.Close()
	}
	return nil
}

func (c *session) failed(sub *subscription, err error) error {
	if errors.Is(err, ErrReject) && !errors.Is(err, ErrUnauthorized) {
		if failure := c.remove(sub); failure != nil {
			return failure
		}
		return c.reject(sub.id)
	}
	return err
}

func (c *session) reject(id string) error {
	return c.write(map[string]string{"type": "reject_subscription", "identifier": id})
}

func (c *session) message(sub *subscription, value any) error {
	return c.write(map[string]any{"identifier": sub.id, "message": value})
}

func (c *session) deliver(e event) error {
	if c.subs[e.sub.id] != e.sub {
		return nil
	}
	if e.err != nil {
		return c.failed(e.sub, e.err)
	}
	err := c.message(e.sub, e.data)
	e.written <- err
	return err
}

func (s *subscription) run(out chan<- event) {
	defer close(s.done)
	send := func(ctx context.Context, v any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.ctx.Err(); err != nil {
			return err
		}
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// A producer may authorize its next message as soon as send
		// returns. Wait for this write, even on an unbuffered handoff.
		// The producer can be canceled while the writer is still busy.
		written := make(chan error, 1)
		select {
		case out <- event{sub: s, data: data, written: written}:
		case <-ctx.Done():
			return ctx.Err()
		case <-s.ctx.Done():
			return s.ctx.Err()
		}
		select {
		case err := <-written:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-s.ctx.Done():
			return s.ctx.Err()
		}
	}
	var err error
	defer func() {
		if recover() != nil {
			err = callbackPanic()
		}
		if err != nil && s.ctx.Err() == nil {
			select {
			case out <- event{sub: s, err: err}:
			case <-s.ctx.Done():
			}
		}
	}()
	err = s.channel.Stream(s.ctx, send)
}
