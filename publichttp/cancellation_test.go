package publichttp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestRequestHandshakeCancellation(t *testing.T) {
	testcases.CancelHandshake(t, func(ctx context.Context, addr string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://1.1.1.1/", nil)
		if err != nil {
			return err
		}
		tr := Transport{Timeout: 10 * time.Second}
		resp, err := tr.roundTrip(req, func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		})
		if resp != nil {
			return errors.Join(err, resp.Body.Close())
		}
		return err
	})
}
