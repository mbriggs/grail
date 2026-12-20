package actioncable_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/internal/sim"
)

func TestPongChurn(t *testing.T) {
	const clients = 100
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var subscribed, closed atomic.Int32
	broadcast := make(chan struct{})
	channel := func(context.Context, json.RawMessage) (actioncable.Channel, error) {
		return actioncable.Channel{Close: func() { closed.Add(1) }, Stream: func(ctx context.Context, send actioncable.Transmit) error {
			if subscribed.Add(1) == clients {
				close(broadcast)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-broadcast:
			}
			if err := send(ctx, "shared"); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		}}, nil
	}
	server := &actioncable.Server{Heartbeat: 50 * time.Millisecond, Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{"Chat": channel}}, nil
	}}
	host := httptest.NewServer(server)
	defer host.Close()
	actors := sim.Actors{Do: func(ctx context.Context, s sim.Step) error { return churnClient(ctx, host.URL, s.Actor) }}
	err := actors.Replay(ctx, clients, 1)
	shutdown := server.Shutdown(ctx)
	if err != nil || shutdown != nil || closed.Load() != clients {
		t.Fatal(err, shutdown, closed.Load())
	}
}

func churnClient(ctx context.Context, url string, index int) error {
	var ping atomic.Bool
	ws, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {url}}, Subprotocols: []string{actioncable.Protocol}, OnPingReceived: func(context.Context, []byte) bool { ping.Store(true); return true }})
	if err != nil {
		return err
	}
	defer func() { _ = ws.CloseNow() }()
	id := fmt.Sprintf(`{"channel":"Chat","client":%d}`, index)
	command := func(cmd string) error {
		return wsjson.Write(ctx, ws, map[string]string{"command": cmd, "identifier": id})
	}
	var confirmed, received bool
	for !received || !ping.Load() {
		var msg frame
		if err := wsjson.Read(ctx, ws, &msg); err != nil {
			return err
		}
		switch msg.Type {
		case "welcome":
			if err := command("subscribe"); err != nil {
				return err
			}
		case "confirm_subscription":
			confirmed = msg.Identifier == id
		case "ping":
		default:
			if !confirmed || msg.Identifier != id || msg.Message != "shared" || received {
				return fmt.Errorf("unexpected frame %+v", msg)
			}
			received = true
		}
	}
	if index%2 == 0 {
		return command("unsubscribe")
	}
	return nil
}
