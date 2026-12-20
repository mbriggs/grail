package actioncable_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

type watch struct {
	Action string `json:"action"`
	Slot   string `json:"slot"`
	Topic  string `json:"topic,omitempty"`
}

func watchAction(listener *cable.Listener) actioncable.Action {
	return func(_ context.Context, raw json.RawMessage) (any, error) {
		var w watch
		if json.Unmarshal(raw, &w) != nil || w.Slot != "room" && w.Slot != "alerts" {
			return nil, actioncable.ErrReject
		}
		switch w.Topic {
		case "":
			return actioncable.StreamChange{Name: w.Slot, Reply: "stopped"}, nil
		case "one", "two", "news":
		default:
			return nil, actioncable.ErrReject
		}
		return actioncable.StreamChange{Name: w.Slot, Stream: func(ctx context.Context, send actioncable.Transmit) error {
			sub, err := listener.Subscribe(ctx, w.Topic)
			if err != nil {
				return err
			}
			defer sub.Close()
			if err := send(ctx, "ready"); err != nil {
				return err
			}
			for {
				msg, err := sub.Next(ctx)
				if err != nil {
					return err
				}
				if err := send(ctx, string(msg.Payload)); err != nil {
					return err
				}
			}
		}}, nil
	}
}

func pause(context.Context, json.RawMessage) (any, error) {
	return actioncable.StopAllStreams{Reply: "paused"}, nil
}

func TestStreamChanges(t *testing.T) {
	streamChanges(t, "")
}

func TestRailsStreamChanges(t *testing.T) {
	streamChanges(t, testcases.Reference(t, "GRAIL_RAILS_ROOT"))
}

func streamChanges(t *testing.T, root string) {
	t.Run("SQLite", func(t *testing.T) { switchTrace(t, root, sqliteLog(t)) })
	t.Run("PostgreSQL", func(t *testing.T) { switchTrace(t, root, cable.Postgres{DB: testdb.Postgres(t, cable.Migrations())}) })
}

func switchTrace(t *testing.T, root string, log retainedLog) {
	listener := cable.Stream{Source: log, PollInterval: 5 * time.Millisecond}.Shared()
	c := open(t, replyServer(map[string]actioncable.Action{"watch": watchAction(listener), "pause": pause}))
	c.expect("welcome", "")
	for _, id := range []string{roomA, roomB} {
		c.send("subscribe", id, "")
		c.expect("confirm_subscription", id)
	}
	var trace [][2]any
	var got [][2]string
	change := func(id, slot, topic string) {
		t.Helper()
		w := watch{"watch", slot, topic}
		trace = append(trace, [2]any{id, w})
		raw, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		c.send("message", id, string(raw))
		want := "ready"
		if topic == "" {
			want = "stopped"
		}
		if reply := c.expect("", id).Message; reply != want {
			t.Fatalf("got %v want %s", reply, want)
		}
	}
	publish := func(topic, id string) {
		t.Helper()
		trace = append(trace, [2]any{nil, topic})
		if _, err := log.Broadcast(c.ctx, topic, []byte(topic)); err != nil {
			t.Fatal(err)
		}
		if reply := c.expect("", id).Message; reply != topic {
			t.Fatal(reply)
		}
		got = append(got, [2]string{id, topic})
	}
	change(roomA, "room", "one")
	change(roomA, "alerts", "news")
	change(roomB, "room", "one")
	change(roomA, "room", "two")
	publish("one", roomB)
	publish("news", roomA)
	publish("two", roomA)
	change(roomA, "room", "")
	change(roomA, "room", "")
	publish("news", roomA)
	publish("one", roomB)
	change(roomB, "room", "two")
	publish("two", roomB)
	change(roomA, "room", "two")
	for range 2 {
		trace = append(trace, [2]any{roomA, watch{Action: "pause"}})
		c.send("message", roomA, `{"action":"pause"}`)
		if reply := c.expect("", roomA).Message; reply != "paused" {
			t.Fatal(reply)
		}
	}
	publish("two", roomB)
	change(roomB, "alerts", "news")
	publish("news", roomB)
	change(roomA, "room", "one")
	publish("one", roomA)
	if root == "" {
		return
	}
	input, err := json.Marshal(trace)
	if err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/actioncable/lib", "-I"+root+"/activesupport/lib", "testdata/switch.rb")
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	var want [][2]string
	if err != nil || json.Unmarshal(out, &want) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Go %v, Rails %s: %v", got, out, err)
	}
}

func TestSwitchRevocation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cause  error
		reason string
	}{
		{"replace", nil, ""},
		{"reject", actioncable.ErrReject, ""},
		{"revoke", actioncable.ErrUnauthorized, "unauthorized"},
		{"cleanup", errors.Join(context.Canceled, errors.New("cleanup failed")), "remote"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var closed, started atomic.Int32
			sending := make(chan struct{})
			old := func(ctx context.Context, send actioncable.Transmit) error {
				// A detached send must unblock while the writer joins this source.
				<-sending
				if err := send(context.WithoutCancel(ctx), "obsolete"); !errors.Is(err, context.Canceled) {
					t.Errorf("send: %v", err)
				}
				closed.Add(1)
				return tc.cause
			}
			next := func(ctx context.Context, send actioncable.Transmit) error {
				started.Add(1)
				if closed.Load() != 1 {
					t.Error("new source started before cleanup")
				}
				return send(ctx, "new")
			}
			replace := func(context.Context, json.RawMessage) (any, error) {
				close(sending)
				return actioncable.StreamChange{Reply: "switched", Stream: next}, nil
			}
			subscribe := func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{Stream: old, Actions: map[string]actioncable.Action{"receive": replace}}, nil
			}
			c := open(t, &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
				return actioncable.Connection{Channels: map[string]actioncable.Subscribe{"History": subscribe}}, nil
			}})
			c.expect("welcome", "")
			c.send("subscribe", roomA, "")
			c.expect("confirm_subscription", roomA)
			c.send("message", roomA, `{}`)
			switch {
			case tc.cause == nil:
				if c.expect("", roomA).Message != "switched" || c.expect("", roomA).Message != "new" {
					t.Fatal("wrong replacement order")
				}
			case errors.Is(tc.cause, actioncable.ErrReject):
				c.expect("reject_subscription", roomA)
			default:
				if f := c.expect("disconnect", ""); f.Reason != tc.reason || f.Reconnect == nil || *f.Reconnect != (tc.reason == "remote") {
					t.Fatal(f)
				}
			}
			if closed.Load() != 1 || tc.cause != nil && started.Load() != 0 {
				t.Fatal(closed.Load(), started.Load())
			}
		})
	}
}

func TestPauseRevocation(t *testing.T) {
	var exited, closed atomic.Int32
	source := func(failure error) actioncable.Stream {
		return func(ctx context.Context, _ actioncable.Transmit) error {
			<-ctx.Done()
			exited.Add(1)
			return failure
		}
	}
	subscribe := func(context.Context, json.RawMessage) (actioncable.Channel, error) {
		return actioncable.Channel{
			Stream: source(actioncable.ErrReject),
			Actions: map[string]actioncable.Action{
				"pause": pause,
				"watch": func(context.Context, json.RawMessage) (any, error) {
					return actioncable.StreamChange{Name: "alerts", Stream: source(actioncable.ErrUnauthorized)}, nil
				},
			},
			Close: func() {
				if exited.Load() != 2 {
					t.Error("channel closed before producers exited")
				}
				closed.Add(1)
			},
		}, nil
	}
	c := open(t, &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{"History": subscribe}}, nil
	}})
	c.expect("welcome", "")
	c.send("subscribe", roomA, "")
	c.expect("confirm_subscription", roomA)
	c.send("message", roomA, `{"action":"watch"}`)
	c.send("message", roomA, `{"action":"pause"}`)
	f := c.expect("disconnect", "")
	if f.Reason != "unauthorized" || f.Reconnect == nil || *f.Reconnect || closed.Load() != 1 {
		t.Fatalf("disconnect %+v, closed %d", f, closed.Load())
	}
}
