package actioncable

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/report"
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

// Subscribe follows future commands for id outside a socket. Close the
// subscription when finished. Socket callbacks only set Connection.Remote.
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
	command, err := id.DisconnectCommand(reconnect)
	if err != nil {
		return err
	}
	_, err = log.Broadcast(ctx, command.Topic, command.Payload)
	return err
}

// DisconnectCommand prepares a disconnect for cable.BroadcastBatch.
// Include it with the application events that change access.
func (id RemoteID) DisconnectCommand(reconnect bool) (cable.Broadcast, error) {
	topic, err := id.topic()
	if err != nil {
		return cable.Broadcast{}, err
	}
	data, err := json.Marshal(control{"disconnect", reconnect})
	return cable.Broadcast{Topic: topic, Payload: data}, err
}

var (
	errRemote = errors.New("actioncable: remote disconnect")
	errStop   = errors.New("actioncable: remote disconnect without reconnect")
)

func (c *session) monitor(ctx context.Context, sub *cable.Subscription) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		//grail:loop daemon
		for {
			msg, err := sub.Next(ctx)
			cmd := control{Reconnect: true}
			if err == nil {
				err = json.Unmarshal(msg.Payload, &cmd)
			}
			if err != nil {
				closed := ctx.Err() != nil && errtree.Only(err, io.EOF)
				c.cancel(errRemote)
				if !closed {
					reportFailure(report.Scope(ctx), "remote", err)
				}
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
