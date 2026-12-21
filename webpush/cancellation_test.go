package webpush

import (
	"context"
	"net"
	"net/netip"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestProviderHandshakeCancellation(t *testing.T) {
	sender, err := New(privateKey, "mailto:ops@example.org")
	if err != nil {
		t.Fatal(err)
	}
	defer sender.CloseIdleConnections()
	ip := netip.MustParseAddr("8.8.8.8")
	testcases.CancelHandshake(t, func(ctx context.Context, addr string) error {
		sender.connections.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
		return sender.Send(ctx, testProviders("example.com", ip), Notification{
			Endpoint: "https://example.com/send", P256dh: browserKey, Auth: authKey, Payload: []byte("ready"),
		})
	})
}
