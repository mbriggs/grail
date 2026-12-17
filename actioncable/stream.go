package actioncable

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/mbriggs/grail/cable"
)

// Forward sends a retained topic as text (string) or as already encoded
// JSON (json.RawMessage). It checks access before subscribing and again
// before forwarding each payload, including messages in the same batch.
// Return ErrReject to revoke the subscription or ErrUnauthorized to
// disconnect. Use StreamFrom for payload-dependent filtering.
func Forward[T string | json.RawMessage](ctx context.Context, listener *cable.Listener, topic string, authorize func(context.Context) error) (Channel, error) {
	if listener == nil || authorize == nil {
		return Channel{}, errors.New("actioncable: Forward requires a listener and authorization callback")
	}
	if err := authorize(ctx); err != nil {
		return Channel{}, err
	}
	return StreamFrom(ctx, listener, topic, func(ctx context.Context, payload []byte) (any, error) {
		if err := authorize(ctx); err != nil {
			return nil, err
		}
		return T(payload), nil
	})
}

// StreamFrom subscribes to a retained topic before channel confirmation.
// Authorize the topic before calling StreamFrom. For each new payload,
// deliver can recheck access and return a value to transmit, nil to skip
// this message, or ErrReject to revoke the subscription.
func StreamFrom(ctx context.Context, listener *cable.Listener, topic string, deliver func(context.Context, []byte) (any, error)) (Channel, error) {
	if listener == nil || deliver == nil {
		return Channel{}, errors.New("actioncable: StreamFrom requires a listener and delivery callback")
	}
	sub, err := listener.Subscribe(ctx, topic)
	if err != nil {
		return Channel{}, err
	}
	stream := func(ctx context.Context, send Transmit) error {
		for {
			msg, err := sub.Next(ctx)
			if err != nil {
				return err
			}
			value, err := deliver(ctx, msg.Payload)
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
