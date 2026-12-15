package actioncable

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/mbriggs/grail/cable"
)

// RemoteID is an application-defined, stable identity shared by all sockets
// to disconnect together. Derive it from authenticated state on the server.
type RemoteID string

// Broadcaster accepts a retained cable log backed by a pool or transaction.
type Broadcaster interface {
	Broadcast(context.Context, string, []byte) (int64, error)
}

func (id RemoteID) topic() (string, error) {
	if id == "" {
		return "", errors.New("actioncable: empty remote identity")
	}
	sum := sha256.Sum256([]byte(id))
	return "action_cable/" + hex.EncodeToString(sum[:]), nil
}

// Subscribe follows future commands for id. Return the result in
// Connection.Remote to transfer ownership to the server.
func (id RemoteID) Subscribe(ctx context.Context, listener *cable.Listener) (*cable.Subscription, error) {
	topic, err := id.topic()
	if err != nil {
		return nil, err
	}
	return listener.Subscribe(ctx, topic)
}

type control struct {
	Type      string `json:"type"`
	Reconnect bool   `json:"reconnect"`
}

// Disconnect asks every current socket for id to close. A successful
// broadcast does not acknowledge that clients have disconnected.
func (id RemoteID) Disconnect(ctx context.Context, log Broadcaster, reconnect bool) error {
	topic, err := id.topic()
	if err != nil {
		return err
	}
	data, err := json.Marshal(control{"disconnect", reconnect})
	if err != nil {
		return err
	}
	_, err = log.Broadcast(ctx, topic, data)
	return err
}

var (
	errRemote = errors.New("actioncable: remote disconnect")
	errStop   = errors.New("actioncable: remote disconnect without reconnect")
)

func (c *session) monitor(sub *cable.Subscription) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			msg, err := sub.Next(c.ctx)
			if err != nil {
				c.cancel(errRemote)
				return
			}
			cmd := control{Reconnect: true}
			if json.Unmarshal(msg.Payload, &cmd) != nil {
				c.cancel(errRemote)
				return
			}
			if cmd.Type != "disconnect" {
				continue
			}
			if cmd.Reconnect {
				c.cancel(errRemote)
			} else {
				c.cancel(errStop)
			}
			return
		}
	}()
	return func() { sub.Close(); <-done }
}
