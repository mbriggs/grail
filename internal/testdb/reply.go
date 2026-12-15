package testdb

import (
	"context"
	"io"
	"net"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
)

// DropNextReply wraps the dialer of a dedicated client. Set the returned
// flag immediately before the target command. Consuming the first nonempty
// read clears the flag and gives pgx an EOF in place of the server bytes.
// Keep a single connection active while armed.
func DropNextReply(cfg *pgx.ConnConfig) *atomic.Bool {
	dial := cfg.DialFunc
	var drop atomic.Bool
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &replyConn{Conn: conn, drop: &drop}, nil
	}
	return &drop
}

type replyConn struct {
	net.Conn
	drop *atomic.Bool
}

func (c *replyConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && c.drop.Swap(false) {
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}
