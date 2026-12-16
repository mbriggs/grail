package actioncable_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testcases"
)

// Keep the actual WebSocket handshake and frames, but remove TCP buffering.
// A successful server write requires a corresponding read by this client.
type pipeTransport struct{ server *actioncable.Server }

func (p pipeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	server, peer := net.Pipe()
	recorder := httptest.NewRecorder()
	go p.server.ServeHTTP(pipeUpgrade{recorder, server}, req)
	synctest.Wait()
	response := recorder.Result()
	response.Body = peer
	return response, nil
}

func TestSlowSubscriber(t *testing.T) {
	run := testcases.Expect(t, 3)
	for _, mode := range []string{"resume", "revoke", "timeout"} {
		run(mode, func(t *testing.T) { synctest.Test(t, func(t *testing.T) { slowSubscriber(t, mode) }) })
	}
}

type replayRoom struct {
	revoked                   atomic.Bool
	checks, closed, connected atomic.Int32
}

func (room *replayRoom) server(t *testing.T) *actioncable.Server {
	log := sqliteLog(t)
	for _, s := range []string{"first", "second", "third"} {
		if _, err := log.Broadcast(t.Context(), "room", []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	listener := cable.Stream{Source: log, BatchSize: 1}.Shared()
	return &actioncable.Server{Heartbeat: time.Minute, Connect: func(r *http.Request) (actioncable.Connection, error) {
		room.connected.Add(1)
		slow := r.URL.Path == "/slow"
		subscribe := func(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
			if slow && room.revoked.Load() {
				return actioncable.Channel{}, actioncable.ErrReject
			}
			sub, err := listener.Resume("room", 0)
			if err != nil {
				return actioncable.Channel{}, err
			}
			return actioncable.Channel{Close: func() {
				sub.Close()
				if slow {
					room.closed.Add(1)
				}
			}, Stream: func(ctx context.Context, send actioncable.Transmit) error {
				for range 3 {
					msg, err := sub.Next(ctx)
					if err != nil {
						return err
					}
					if slow {
						room.checks.Add(1)
						if room.revoked.Load() {
							return actioncable.ErrReject
						}
					}
					if err := send(ctx, []any{msg.Position, string(msg.Payload)}); err != nil {
						return err
					}
				}
				return nil
			}}, nil
		}
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{"Room": subscribe}}, nil
	}}
}

func slowSubscriber(t *testing.T, mode string) {
	var room replayRoom
	srv := room.server(t)
	const id = `{"channel":"Room"}`
	connect := func(path string) client {
		ws, _, err := websocket.Dial(t.Context(), "ws://example.org/"+path, &websocket.DialOptions{
			HTTPClient:   &http.Client{Transport: pipeTransport{srv}},
			HTTPHeader:   http.Header{"Origin": {"http://example.org"}},
			Subprotocols: []string{actioncable.Protocol},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.CloseNow() })
		c := client{t, t.Context(), ws}
		c.expect("welcome", "")
		c.send("subscribe", id, "")
		return c
	}
	read := func(c client, values ...string) {
		for i, want := range values {
			if got := c.expect("", id).Message; !reflect.DeepEqual(got, []any{float64(i + 1), want}) {
				t.Fatalf("got %v want %s", got, want)
			}
		}
	}
	slow := connect("slow")
	slow.expect("confirm_subscription", id)
	synctest.Wait()
	start := time.Now()
	fast := connect("fast")
	fast.expect("confirm_subscription", id)
	read(fast, "first", "second", "third")
	synctest.Wait()
	if elapsed := time.Since(start); elapsed != 0 || room.checks.Load() != 1 || room.closed.Load() != 0 {
		t.Errorf("while blocked: %v, checked %d, closed %d", elapsed, room.checks.Load(), room.closed.Load())
	}
	switch mode {
	case "resume":
		read(slow, "first", "second", "third")
	case "revoke":
		room.revoked.Store(true)
		read(slow, "first")
		if f := slow.expect("reject_subscription", id); f.Message != nil {
			t.Fatal(f)
		}
		connect("slow").expect("reject_subscription", id)
	case "timeout":
		time.Sleep(5*time.Second - time.Nanosecond)
		synctest.Wait()
		if room.closed.Load() != 0 {
			t.Fatal("closed early")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if room.closed.Load() != 1 || room.checks.Load() != 1 {
			t.Fatalf("timeout: closed %d, checked %d", room.closed.Load(), room.checks.Load())
		}
		if _, _, err := slow.ws.Read(t.Context()); err == nil {
			t.Fatal("timed out frame arrived")
		}
		again := connect("slow")
		again.expect("confirm_subscription", id)
		read(again, "first", "second", "third")
	}
}

// Inject the same transport failure as a write deadline, before the
// second payload reaches the network. The client owns its replay cursor.
type failSecondWrite struct{ net.Conn }

func (c failSecondWrite) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"second"`)) {
		return 0, os.ErrDeadlineExceeded
	}
	return c.Conn.Write(p)
}

func TestRailsWriteRecovery(t *testing.T) {
	bundle := railsBundle(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var room replayRoom
	s := room.server(t)
	var first atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if first.CompareAndSwap(false, true) {
			w = wrappedUpgrade{w, func(c net.Conn) net.Conn { return failSecondWrite{c} }}
		}
		s.ServeHTTP(w, r)
	}))
	defer server.Close()
	cmd := exec.CommandContext(ctx, "node", "testdata/recovery.mjs", bundle, "ws"+strings.TrimPrefix(server.URL, "http"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %.1200s", err, out)
	}
	if room.connected.Load() != 2 {
		t.Fatal(room.connected.Load())
	}
}
