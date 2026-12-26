package actioncable

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"sync"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/report"
)

// Subscribe receives the complete identifier object. Return after registering
// any event sources so the client can rely on confirmation as a barrier.
type Subscribe func(context.Context, jsontext.Value) (Channel, error)

// Action receives the complete decoded data object, including "action".
// A non-nil result is sent to this subscription only.
type Action func(context.Context, jsontext.Value) (any, error)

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

// StreamChange is an Action result that replaces one producer on this
// subscription. Name is an application-defined slot, empty for Channel.Stream.
// A nil Stream stops the slot. Reply follows the usual Action reply rules
// after the previous producer exits, before any new producer messages.
type StreamChange struct {
	Reply  any
	Stream Stream
	Name   string
}

// StopAllStreams is an Action result that stops every producer on the
// invoking subscription, including Channel.Stream. The channel stays open
// for further actions. Reply is sent after successful cleanup.
type StopAllStreams struct {
	Reply any
}

// Streams runs independent producers on one subscription. Each source keeps
// its own order. An error cancels its siblings before channel cleanup runs.
// Returning nil ends only that producer.
func Streams(sources ...Stream) Stream {
	return func(ctx context.Context, send Transmit) error {
		groupCtx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		var group sync.WaitGroup
		var first sync.Once
		selected := -1
		results := make([]error, len(sources))
		for i, source := range sources {
			group.Go(func() {
				err := runStream(groupCtx, source, send)
				results[i] = err
				if err != nil {
					first.Do(func() {
						selected = i
						cancel(err)
					})
				}
			})
		}
		group.Wait()
		// A denial during cleanup still takes precedence over a rejection.
		// Report the other failures here. The caller handles the selected one.
		for i, err := range results {
			if errors.Is(err, ErrUnauthorized) || errors.Is(err, errCallbackPanic) {
				selected = i
				break
			}
		}
		if selected < 0 {
			return nil
		}
		for i, err := range results {
			if i != selected && !errtree.Only(err, context.Canceled) {
				reportFailure(ctx, "stream", err)
			}
		}
		return results[selected]
	}
}

func runStream(ctx context.Context, stream Stream, send Transmit) (err error) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			err = callbackPanic(ctx)
		}
	}()
	return stream(ctx, send)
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
	channel Channel
	ctx     context.Context //nolint:containedctx // Cancel all producers when the subscription stops.
	cancel  context.CancelFunc
	sources map[string]producer
	id      string
}

type producer struct {
	cancel context.CancelFunc
	done   chan error
}

type event struct {
	source  context.Context //nolint:containedctx // Reject queued events from a stopped producer.
	err     error
	sub     *subscription
	written chan error
	data    jsontext.Value
}

func (c *session) execute(conn Connection, cmd command) error {
	sub := c.subs[cmd.Identifier]
	switch cmd.Command {
	case "subscribe":
		if sub != nil {
			return nil
		}
		return c.subscribe(conn, cmd.Identifier)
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
		raw := jsontext.Value(cmd.Data)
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
		ctx := report.Scope(sub.ctx)
		reply, err := action(ctx, raw)
		if err != nil {
			reportFailure(ctx, "action", err)
			return c.failed(sub, err)
		}
		return c.respond(sub, reply)
	default:
		return errInvalid
	}
	return nil
}

func (s *subscription) start(name string, stream Stream, out chan<- event) {
	if s.sources == nil {
		s.sources = make(map[string]producer)
	}
	ctx, cancel := context.WithCancel(report.Scope(s.ctx))
	done := make(chan error, 1)
	s.sources[name] = producer{cancel, done}
	go func() { err := s.run(ctx, stream, out); cancel(); done <- err }()
}

// The writer cannot receive an event while it joins a producer. Cancellation
// releases a pending handoff. Check the result here so revocation cannot
// disappear behind a concurrent change of source.
func (s *subscription) stop(name string) error {
	p, ok := s.sources[name]
	if !ok {
		return nil
	}
	delete(s.sources, name)
	p.cancel()
	err := <-p.done
	if errtree.Only(err, context.Canceled) {
		return nil
	}
	return err
}

// Cancel all peers before joining any of them. Cleanup in one producer
// may depend on another observing cancellation.
func (s *subscription) stopAll() error {
	for _, p := range s.sources {
		p.cancel()
	}
	var failure error
	for name := range s.sources {
		if err := s.stop(name); streamPriority(err) > streamPriority(failure) {
			failure = err
		}
	}
	return failure
}

// Map iteration order must not determine whether the client can reconnect.
func streamPriority(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errCallbackPanic):
		return 4
	case errors.Is(err, ErrUnauthorized):
		return 3
	case errors.Is(err, ErrReject):
		return 1
	default:
		return 2
	}
}

func (c *session) respond(sub *subscription, reply any) error {
	switch change := reply.(type) {
	case *StopAllStreams:
		if change == nil {
			return nil
		}
		return c.respond(sub, *change)
	case *StreamChange:
		if change == nil {
			return nil
		}
		return c.respond(sub, *change)
	case StopAllStreams:
		if err := sub.stopAll(); err != nil {
			return c.failed(sub, err)
		}
		reply = change.Reply
	case StreamChange:
		if err := sub.stop(change.Name); err != nil {
			return c.failed(sub, err)
		}
		if change.Stream != nil && sub.ctx.Err() == nil {
			sub.start(change.Name, change.Stream, c.events)
		}
		reply = change.Reply
	}
	return c.sendReply(sub, reply)
}

func (c *session) sendReply(sub *subscription, reply any) error {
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
	if failure := sub.stopAll(); errors.Is(failure, ErrUnauthorized) || errors.Is(failure, errCallbackPanic) {
		err = failure
	}
	if sub.channel.Close != nil {
		defer func() {
			if v := recover(); v != nil {
				assert.Rethrow(v)
				err = callbackPanic(sub.ctx)
			}
		}()
		sub.channel.Close()
	}
	return err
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
	// A canceled source may have lost the race with a replacement.
	// Its payload must never reach the new subscription.
	select {
	case <-e.source.Done():
		return nil
	default:
	}
	err := c.message(e.sub, e.data)
	if c.writeFailed {
		e.written <- &writeFailure{err}
	} else {
		e.written <- err
	}
	return err
}

// outcome prefers a finished write to the cancellation that followed it, such as a
// client that unsubscribes once it has the message.
func outcome(written <-chan error, canceled error) error {
	select {
	case err := <-written:
		return err
	default:
		return canceled
	}
}

func (s *subscription) run(source context.Context, stream Stream, out chan<- event) (err error) {
	send := func(ctx context.Context, v any) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if sourceErr := source.Err(); sourceErr != nil {
			return sourceErr
		}
		data, encodeErr := json.Marshal(v)
		if encodeErr != nil {
			return encodeErr
		}
		if opErr := ctx.Err(); opErr != nil {
			return opErr
		}
		// A producer may authorize its next message as soon as send
		// returns. Wait for this write, even on an unbuffered handoff.
		// The producer can be canceled while the writer is still busy.
		written := make(chan error, 1)
		select {
		case out <- event{source: source, sub: s, data: data, written: written}:
		case <-ctx.Done():
			return ctx.Err()
		case <-source.Done():
			return source.Err()
		}
		select {
		case writtenErr := <-written:
			return writtenErr
		case <-ctx.Done():
			return outcome(written, ctx.Err())
		case <-source.Done():
			return outcome(written, source.Err())
		}
	}
	err = runStream(source, stream, send)
	reportFailure(source, "stream", err)
	if err != nil && source.Err() == nil {
		select {
		case out <- event{source: source, sub: s, err: err}:
		case <-source.Done():
		}
	}
	return err
}

func (c *session) subscribe(conn Connection, identifier string) error {
	var params struct {
		Channel string `json:"channel"`
	}
	raw := jsontext.Value(identifier)
	if json.Unmarshal(raw, &params) != nil {
		return c.reject(identifier)
	}
	handler := conn.Channels[params.Channel]
	if handler == nil || len(c.subs) >= c.max {
		return c.reject(identifier)
	}
	ctx, cancel := context.WithCancel(report.Scope(c.ctx))
	sub := &subscription{id: identifier, ctx: ctx, cancel: cancel}
	c.subs[sub.id] = sub
	assert.That(len(c.subs) <= c.max, "actioncable: subscription capacity exceeded")
	assert.NotNil(sub.cancel, "actioncable: active subscription without owner")
	assert.NotNil(handler, "actioncable: missing channel handler")
	channel, err := handler(ctx, raw)
	sub.channel = channel
	if err != nil {
		reportFailure(ctx, "subscribe", err)
		return c.failed(sub, err)
	}
	if err := c.write(map[string]string{"type": "confirm_subscription", "identifier": sub.id}); err != nil {
		return err
	}
	if channel.Stream != nil {
		sub.start("", channel.Stream, c.events)
		sub.channel.Stream = nil
	}
	return nil
}
