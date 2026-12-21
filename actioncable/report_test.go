package actioncable_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/report"
)

const secret = "private socket detail"

type socketReports struct {
	events []report.Event
	logs   bytes.Buffer
	mu     sync.Mutex
}

func (r *socketReports) observe(s *actioncable.Server) {
	s.Logger = slog.New(slog.NewTextHandler(&r.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s.OnError = func(_ context.Context, e report.Event) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.events = append(r.events, e)
	}
}

func (r *socketReports) check(c client, s *actioncable.Server, ops ...string) []report.Event {
	t := c.t
	t.Helper()
	closeSocket(t, c.ws)
	if err := s.Shutdown(c.ctx); err != nil {
		t.Fatal(err)
	}
	logs := r.logs.String()
	if strings.Contains(logs, secret) || strings.Count(logs, "application error") != len(ops) {
		t.Fatalf("expected one redacted log per failure %q, got %s", ops, logs)
	}
	if len(r.events) != len(ops) {
		t.Fatalf("got %d reports, want %v", len(r.events), ops)
	}
	for i, op := range ops {
		e := r.events[i]
		if e.Source != "application.action_cable."+op || e.Handled || e.Severity != report.Error || e.Err == nil || len(e.Stack) == 0 {
			t.Fatalf("unexpected %s event: %s %v %v %v", op, e.Source, e.Handled, e.Severity, e.Err)
		}
	}
	return r.events
}

func TestSocketReports(t *testing.T) {
	t.Setenv("GRAIL_ENV", "production")
	t.Setenv("GRAIL_DEBUG_ERRORS", "1")
	t.Run("joined rejections", testJoinedRejections)
	t.Run("repeated actions", testRepeatedActions)
	t.Run("failed cleanup", testFailedCleanup)
	t.Run("panic", testPanicReport)
	t.Run("remote command", testRemoteReport)
	t.Run("cancellation", testCanceledStream)
	t.Run("inheritance", testInheritedReports)
}

func testRepeatedActions(t *testing.T) {
	errDB := errors.New(secret)
	s := replyServer(map[string]actioncable.Action{
		"receive": func(ctx context.Context, _ json.RawMessage) (any, error) {
			report.Send(ctx, errDB, report.Options{Source: "application.action_cable.history", Unhandled: true})
			return "retry", nil
		},
	})
	var r socketReports
	r.observe(s)
	c := open(t, s)
	c.expect("welcome", "")
	c.send("subscribe", roomA, "")
	c.expect("confirm_subscription", roomA)
	for range 2 {
		c.send("message", roomA, "{}")
		c.expect("", roomA)
	}
	r.check(c, s, "history", "history")
}

func testJoinedRejections(t *testing.T) {
	errDB := errors.New(secret)
	joined := errors.Join(actioncable.ErrReject, errDB)
	s := replyServer(map[string]actioncable.Action{
		"reject": func(context.Context, json.RawMessage) (any, error) {
			return nil, fmt.Errorf("denied: %w", actioncable.ErrReject)
		},
		"receive": func(context.Context, json.RawMessage) (any, error) {
			return nil, joined
		},
		"leave": func(context.Context, json.RawMessage) (any, error) {
			return nil, fmt.Errorf("leaving: %w", actioncable.ErrUnauthorized)
		},
	})
	var r socketReports
	r.observe(s)
	c := open(t, s)
	c.expect("welcome", "")
	for _, cmd := range []string{`{"action":"reject"}`, "{}", "{}", `{"action":"leave"}`} {
		c.send("subscribe", roomA, "")
		c.expect("confirm_subscription", roomA)
		c.send("message", roomA, cmd)
		if cmd == `{"action":"leave"}` {
			if f := c.expect("disconnect", ""); f.Reason != "unauthorized" {
				t.Fatal(f)
			}
		} else {
			c.expect("reject_subscription", roomA)
		}
	}
	for _, e := range r.check(c, s, "action", "action") {
		if !errors.Is(e.Err, errDB) || !errors.Is(e.Err, actioncable.ErrReject) {
			t.Fatal(e.Err)
		}
	}
}

func streamServer(stream actioncable.Stream) *actioncable.Server {
	return &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{
			"History": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{Stream: stream}, nil
			},
		}}, nil
	}}
}

func testFailedCleanup(t *testing.T) {
	errDB := errors.New(secret)
	s := streamServer(actioncable.Streams(
		func(context.Context, actioncable.Transmit) error { return errDB },
		func(ctx context.Context, _ actioncable.Transmit) error {
			<-ctx.Done()
			return actioncable.ErrUnauthorized
		},
	))
	var r socketReports
	r.observe(s)
	c := open(t, s)
	c.expect("welcome", "")
	c.send("subscribe", roomA, "")
	c.expect("confirm_subscription", roomA)
	if f := c.expect("disconnect", ""); f.Reason != "unauthorized" {
		t.Fatal(f)
	}
	if got := r.check(c, s, "stream")[0]; !errors.Is(got.Err, errDB) {
		t.Fatal(got.Err)
	}
}

func testPanicReport(t *testing.T) {
	s := streamServer(func(context.Context, actioncable.Transmit) error { panic(secret) })
	var r socketReports
	r.observe(s)
	c := open(t, s)
	c.expect("welcome", "")
	c.send("subscribe", roomA, "")
	c.expect("confirm_subscription", roomA)
	if f := c.expect("disconnect", ""); f.Reconnect == nil || *f.Reconnect || f.Reason != "remote" {
		t.Fatal(f)
	}
	got := r.check(c, s, "panic")[0]
	if strings.Contains(got.Err.Error(), secret) || !bytes.Contains(got.Stack, []byte("testPanicReport")) {
		t.Fatal(got.Err, string(got.Stack))
	}
}

func testCanceledStream(t *testing.T) {
	s := streamServer(func(ctx context.Context, _ actioncable.Transmit) error { <-ctx.Done(); return ctx.Err() })
	var r socketReports
	r.observe(s)
	c := open(t, s)
	c.expect("welcome", "")
	c.send("subscribe", roomA, "")
	c.expect("confirm_subscription", roomA)
	c.send("unsubscribe", roomA, "")
	c.send("subscribe", roomA, "")
	c.expect("confirm_subscription", roomA)
	r.check(c, s)
}

func testRemoteReport(t *testing.T) {
	log := sqliteLog(t)
	const id actioncable.RemoteID = "commands"
	command, err := id.DisconnectCommand(false)
	if err != nil {
		t.Fatal(err)
	}
	s := &actioncable.Server{Listener: &cable.Listener{Source: log, PollInterval: time.Millisecond}, Connect: func(req *http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Remote: id}, nil
	}}
	var r socketReports
	r.observe(s)
	c := open(t, s)
	c.expect("welcome", "")
	if _, err := log.Broadcast(c.ctx, command.Topic, []byte(`{"reconnect":"private socket detail"}`)); err != nil {
		t.Fatal(err)
	}
	c.expect("disconnect", "")
	r.check(c, s, "remote")
}

func testInheritedReports(t *testing.T) {
	errDB := errors.New(secret)
	s := &actioncable.Server{Connect: func(req *http.Request) (actioncable.Connection, error) {
		report.Send(req.Context(), errDB, report.Options{Source: "application.authenticate", Unhandled: true})
		return actioncable.Connection{}, fmt.Errorf("connect: %w", errDB)
	}}
	got := make(chan report.Event, 3)
	s.OnError = func(context.Context, report.Event) { panic(secret) }
	c := open(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := report.WithSubscriber(r.Context(), "observer", func(_ context.Context, e report.Event) { got <- e })
		s.ServeHTTP(w, r.WithContext(ctx))
	}))
	c.expect("disconnect", "")
	if len(got) != 1 || (<-got).Source != "application.authenticate" {
		t.Fatal("inherited observer missed the original failure or received a duplicate")
	}
}
