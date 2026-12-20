package actioncable

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Stop the socket before the writer processes a live subscription's
// message. The producer must get the original error through its wrapper.
func TestProducerWriteFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		if err := peer.CloseNow(); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	socket, _, err := websocket.Dial(ctx, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := socket.CloseNow(); err != nil {
		t.Fatal(err)
	}
	sub := &subscription{id: "chat", ctx: ctx}
	c := session{ctx: ctx, ws: socket, subs: map[string]*subscription{sub.id: sub}}
	e := event{sub: sub, source: ctx, data: []byte("1"), written: make(chan error, 1)}
	cause := c.deliver(e)
	if cause == nil || !c.writeFailed {
		t.Fatalf("closed WebSocket write: %v", cause)
	}
	select {
	case got := <-e.written:
		if !errors.Is(got, cause) {
			t.Fatalf("producer lost socket error: %v, want %v", got, cause)
		}
		if !expectedError(ctx, fmt.Errorf("send: %w", got)) {
			t.Fatal("socket failure reported as a producer error")
		}
		if expectedError(ctx, errors.Join(got, errors.New("database offline"))) {
			t.Fatal("socket failure suppressed a separate producer error")
		}
	default:
		t.Fatal("writer did not notify the producer")
	}
}
