// Package fault exercises transport failures on real client connections.
package fault

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

// CancelHandshake accepts a single local TLS connection but never answers
// the ClientHello. Cancellation must release both the client and the peer.
// A canceled function that leaves a dial running in the background fails.
func CancelHandshake(t *testing.T, request func(context.Context, string) error) {
	t.Helper()
	var lc net.ListenConfig
	listener, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, listener)
	limit := time.Now().Add(8 * time.Second)
	if err = listener.(*net.TCPListener).SetDeadline(limit); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(t.Context(), limit)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- request(ctx, listener.Addr().String()) }()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, peer)
	awaitHello(t, peer, limit)
	// Shorter than the production handshake deadlines. The peer sees
	// whether the client actually freed its socket after returning.
	if err = peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err = <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled handshake returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("request remained blocked after cancellation")
	}
	if _, err = io.Copy(io.Discard, peer); err != nil {
		t.Fatalf("peer did not receive EOF after cancellation: %v", err)
	}
}

func awaitHello(t *testing.T, peer net.Conn, limit time.Time) {
	t.Helper()
	// Five bytes of TLS record header, then the ClientHello message type.
	if err := peer.SetDeadline(limit); err != nil {
		t.Fatal(err)
	}
	var header [6]byte
	if _, err := io.ReadFull(peer, header[:]); err != nil || header[0] != 22 || header[1] != 3 || header[5] != 1 {
		t.Fatalf("expected TLS handshake, received %x: %v", header, err)
	}
}
