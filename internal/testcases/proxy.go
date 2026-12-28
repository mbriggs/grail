package testcases

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
)

// Proxy stands between a client and a real server, and can make the server go silent as a
// paused one does: it still accepts connections and data, but nothing answers.
type Proxy struct {
	target string
	ln     net.Listener
	// Each is closed unless that direction is frozen.
	requests, replies chan struct{}
	conns             map[net.Conn]struct{}
	copies            sync.WaitGroup
	mu                sync.Mutex
	closed            bool
	down              bool
}

// NewProxy forwards to a TCP address or the path of a Unix socket until the test ends.
func NewProxy(t testing.TB, target string) *Proxy {
	t.Helper()
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{target: target, ln: ln, requests: make(chan struct{}), replies: make(chan struct{}), conns: make(map[net.Conn]struct{})}
	close(p.requests)
	close(p.replies)
	p.copies.Go(p.accept)
	t.Cleanup(p.close)
	return p
}

func (p *Proxy) Port() uint16 {
	return uint16(p.ln.Addr().(*net.TCPAddr).Port) //nolint:gosec // A port fits.
}

// Freeze keeps back all bytes in both directions until Heal.
func (p *Proxy) Freeze() {
	p.mu.Lock()
	defer p.mu.Unlock()
	freeze(&p.requests)
	freeze(&p.replies)
}

// Mute keeps back only the replies. The server does what it's asked.
func (p *Proxy) Mute() {
	p.mu.Lock()
	defer p.mu.Unlock()
	freeze(&p.replies)
}

func freeze(thaw *chan struct{}) {
	select {
	case <-*thaw:
		*thaw = make(chan struct{})
	default:
	}
}

// Drop ends every connection, and each new one at once, until Heal.
func (p *Proxy) Drop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = true
	for c := range p.conns {
		_ = c.Close()
	}
}

// Heal delivers what a freeze kept back, and accepts new connections again.
func (p *Proxy) Heal() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.heal()
}

func (p *Proxy) heal() {
	p.down = false
	for _, thaw := range []chan struct{}{p.requests, p.replies} {
		select {
		case <-thaw:
		default:
			close(thaw)
		}
	}
}

func (p *Proxy) close() {
	p.mu.Lock()
	p.closed = true
	_ = p.ln.Close()
	for c := range p.conns {
		_ = c.Close()
	}
	p.heal()
	p.mu.Unlock()
	p.copies.Wait()
}

func (p *Proxy) accept() {
	for {
		client, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.copies.Go(func() { p.serve(client) })
	}
}

func (p *Proxy) serve(client net.Conn) {
	defer func() { _ = client.Close() }()
	if !p.track(client) {
		return
	}
	defer p.forget(client)
	network := "tcp"
	if p.target[0] == '/' {
		network = "unix"
	}
	server, err := new(net.Dialer).DialContext(context.Background(), network, p.target)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	if !p.track(server) {
		return
	}
	defer p.forget(server)
	var back sync.WaitGroup
	back.Go(func() {
		p.pass(client, server, &p.replies)
		_ = client.Close()
	})
	p.pass(server, client, &p.requests)
	_ = server.Close()
	back.Wait()
}

func (p *Proxy) track(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.down {
		return false
	}
	p.conns[c] = struct{}{}
	return true
}

func (p *Proxy) forget(c net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.conns, c)
}

func (p *Proxy) pass(to io.Writer, from io.Reader, gate *chan struct{}) {
	buf := make([]byte, 32<<10)
	for {
		n, err := from.Read(buf)
		p.mu.Lock()
		thaw := *gate
		p.mu.Unlock()
		<-thaw
		if n > 0 {
			if _, writeErr := to.Write(buf[:n]); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
