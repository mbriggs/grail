package mailer

import (
	"context"
	"net"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestRelayHandshakeCancellation(t *testing.T) {
	testcases.CancelHandshake(t, func(ctx context.Context, addr string) error {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return err
		}
		r := relay{host: host, port: port, implicit: true}
		return r.submit(ctx, relayMessage())
	})
}
