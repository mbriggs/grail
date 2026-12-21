package testcases

import (
	"io"
	"net"
	"sync/atomic"
)

// Replies arms a one-shot fault on a dedicated connection or a single-slot
// pool. Install Wrap before dialing, then arm immediately before sending the
// operation. The returned channel closes on actual bytes from the server.
type Replies struct {
	next atomic.Pointer[interruption]
}

type interruption struct {
	seen  chan struct{}
	stall bool
}

func (r *Replies) Wrap(c net.Conn) net.Conn {
	return &interruptedConn{Conn: c, replies: r}
}

// Stall drains incoming bytes until a real socket deadline or close.
func (r *Replies) Stall() <-chan struct{} { return r.arm(true) }

// Truncate delivers just the first byte of a frame, then unexpected EOF.
func (r *Replies) Truncate() <-chan struct{} { return r.arm(false) }

func (r *Replies) arm(stall bool) <-chan struct{} {
	next := &interruption{seen: make(chan struct{}), stall: stall}
	if !r.next.CompareAndSwap(nil, next) {
		panic("reply fault already armed")
	}
	return next.seen
}

type interruptedConn struct {
	net.Conn
	replies *Replies
	cut     atomic.Bool
}

func (c *interruptedConn) Read(p []byte) (int, error) {
	if c.cut.Load() {
		return 0, io.ErrUnexpectedEOF
	}
	n, err := c.Conn.Read(p)
	if n == 0 {
		return n, err
	}
	fault := c.replies.next.Swap(nil)
	if fault == nil {
		return n, err
	}
	close(fault.seen)
	if !fault.stall {
		c.cut.Store(true)
		return 1, nil
	}
	for err == nil {
		_, err = c.Conn.Read(p)
	}
	return 0, err
}
