package actioncable

import (
	"context"
	"encoding/json/jsontext"
	"errors"

	"github.com/mbriggs/grail/cable"
)

// SubscribeTo returns a handler for a server-selected topic. It ignores
// client parameters. Each subscription opens its own live cursor and runs
// the same access checks as [Forward].
func SubscribeTo[T string | jsontext.Value](listener *cable.Listener, topic string, authorize func(context.Context) error) Subscribe {
	return func(ctx context.Context, _ jsontext.Value) (Channel, error) {
		return Forward[T](ctx, listener, topic, authorize)
	}
}

// Forward sends a retained topic as text (string) or as already encoded
// JSON (jsontext.Value). It checks access before subscribing and again
// before forwarding each payload, including messages in the same batch.
// Return ErrReject to revoke the subscription or ErrUnauthorized to
// disconnect. Use StreamFrom for payload-dependent filtering.
func Forward[T string | jsontext.Value](ctx context.Context, listener *cable.Listener, topic string, authorize func(context.Context) error) (Channel, error) {
	if listener == nil || authorize == nil {
		return Channel{}, errors.New("actioncable: Forward requires a listener and authorization callback")
	}
	if err := authorize(ctx); err != nil {
		return Channel{}, err
	}
	sub, err := listener.Subscribe(ctx, topic)
	if err != nil {
		return Channel{}, err
	}
	return StreamFrom(sub, func(ctx context.Context, event cable.Message) (any, error) {
		if err := authorize(ctx); err != nil {
			return nil, err
		}
		return T(event.Payload), nil
	})
}

// StreamFrom takes ownership of a subscription, including on error.
// Authorize the topic and call Listener.Subscribe or Listener.Resume before
// channel confirmation. For each event, deliver can recheck access and
// return a value to transmit, nil to skip, or ErrReject to revoke access.
func StreamFrom(sub *cable.Subscription, deliver func(context.Context, cable.Message) (any, error)) (Channel, error) {
	if sub == nil || deliver == nil {
		if sub != nil {
			sub.Close()
		}
		return Channel{}, errors.New("actioncable: StreamFrom requires a subscription and delivery callback")
	}
	stream := func(ctx context.Context, send Transmit) error {
		//grail:loop daemon
		for {
			msg, err := sub.Next(ctx)
			if err != nil {
				return err
			}
			value, err := deliver(ctx, msg)
			if err != nil {
				return err
			}
			if value != nil {
				if err := send(ctx, value); err != nil {
					return err
				}
			}
		}
	}
	return Channel{Close: sub.Close, Stream: stream}, nil
}
