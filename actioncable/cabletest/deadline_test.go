package cabletest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
)

// Time can run out just after a heartbeat, before the next read starts. The WebSocket is
// closed by then, but the test should hear that nothing arrived in time.
func TestDeadlineBetweenHeartbeats(t *testing.T) {
	t.Parallel()
	sockets := &actioncable.Server{Heartbeat: time.Millisecond, Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{}, nil
	}}
	server := httptest.NewServer(sockets)
	defer server.Close()
	defer func() {
		if err := sockets.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	}()
	for range 50 {
		client := Dial(t, server.Client(), server.URL)
		client.Read()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
		var err error
		for err == nil {
			_, err = client.receive(ctx)
			time.Sleep(time.Millisecond) // Time runs out here in most rounds.
		}
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("lost the reason", err)
		}
	}
}
