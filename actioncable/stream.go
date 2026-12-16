package actioncable

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/cable"
)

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
