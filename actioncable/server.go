// Package actioncable serves the Action Cable JSON protocol over WebSockets.
package actioncable

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"grail/cable"
)

const Protocol = "actioncable-v1-json"

var (
	// ErrUnauthorized terminates the connection without reconnecting.
	ErrUnauthorized = errors.New("actioncable: unauthorized")
	// ErrReject removes only the affected subscription.
	ErrReject  = errors.New("actioncable: subscription rejected")
	errRestart = errors.New("actioncable: server restarting")
	errInvalid = errors.New("actioncable: invalid request")
)

// Server is an HTTP handler. Configure it before serving. Connect is
// required and runs once per accepted socket, before the welcome frame.
type Server struct {
	Origin           string // Exact public HTTP(S) origin. Defaults to the request origin.
	Connect          func(*http.Request) (Connection, error)
	Heartbeat        time.Duration // Defaults to three seconds.
	MaxSubscriptions int           // Defaults to 64 per connection.
	ReadLimit        int64         // Maximum bytes per command. Defaults to 32 KiB.

	mu      sync.Mutex
	clients map[*session]struct{}
	stopped bool
	drained chan struct{}
}

// Connection is private to one socket. Check runs on heartbeats.
// Close runs after every channel has stopped.
type Connection struct {
	Remote   *cable.Subscription // Optional private disconnect commands, one subscription per socket.
	Channels map[string]Subscribe
	Check    func(context.Context) error
	Close    func()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	origin := s.Origin
	if origin == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		origin = scheme + "://" + r.Host
	}
	if origins := r.Header.Values("Origin"); len(origins) != 1 || origins[0] != origin || !(strings.HasPrefix(origin, "http://") || strings.HasPrefix(origin, "https://")) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if s.Connect == nil || s.Heartbeat < 0 || s.MaxSubscriptions < 0 || s.ReadLimit < 0 {
		http.Error(w, "Unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(r.Context()))
	defer cancel(nil)
	c := &session{
		ctx: ctx, cancel: cancel,
		subs:   make(map[string]*subscription),
		events: make(chan event),
		max:    s.MaxSubscriptions,
	}
	if c.max == 0 {
		c.max = 64
	}
	if !s.register(c) {
		http.Error(w, "Unavailable", http.StatusServiceUnavailable)
		return
	}
	defer s.unregister(c)
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Protocol}, OriginPatterns: []string{origin}})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	if ws.Subprotocol() != Protocol {
		ws.Close(websocket.StatusProtocolError, "expected "+Protocol)
		return
	}
	limit := s.ReadLimit
	if limit == 0 {
		limit = 32 << 10
	}
	ws.SetReadLimit(limit)
	c.ws = ws
	period := s.Heartbeat
	if period == 0 {
		period = 3 * time.Second
	}
	err = c.serve(r.WithContext(ctx), s.Connect, period)
	switch cause := context.Cause(ctx); cause {
	case errRestart, errStop, errRemote:
		err = cause
	}
	if err != nil {
		c.disconnect(err)
	}
}

func (s *Server) register(c *session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false
	}
	if s.clients == nil {
		s.clients = make(map[*session]struct{})
	}
	s.clients[c] = struct{}{}
	return true
}

func (s *Server) unregister(c *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.clients, c)
	if s.stopped && len(s.clients) == 0 {
		close(s.drained)
	}
}

// Shutdown refuses new connections, requests reconnect on active sockets,
// and waits for their channel and connection cleanup.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if !s.stopped {
		s.stopped = true
		s.drained = make(chan struct{})
		if len(s.clients) == 0 {
			close(s.drained)
		}
		for c := range s.clients {
			c.cancel(errRestart)
		}
	}
	done := s.drained
	s.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type session struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	ws     *websocket.Conn
	subs   map[string]*subscription
	events chan event
	max    int
}

func (c *session) write(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, data)
}

func (c *session) disconnect(err error) {
	reason, reconnect := "remote", true
	switch {
	case errors.Is(err, errStop):
		reconnect = false
	case errors.Is(err, ErrUnauthorized):
		reason, reconnect = "unauthorized", false
	case errors.Is(err, errInvalid):
		reason, reconnect = "invalid_request", false
	case errors.Is(err, errRestart):
		reason = "server_restart"
	}
	if c.write(map[string]any{"type": "disconnect", "reason": reason, "reconnect": reconnect}) == nil {
		c.ws.Close(websocket.StatusNormalClosure, "")
	}
}

func (c *session) serve(r *http.Request, connect func(*http.Request) (Connection, error), period time.Duration) error {
	commands := make(chan command)
	go c.read(commands)
	conn, err := connect(r)
	if conn.Close != nil {
		defer conn.Close()
	}
	if conn.Remote != nil {
		if err != nil {
			conn.Remote.Close()
		} else {
			stop := c.monitor(conn.Remote)
			defer stop()
		}
	}
	defer func() {
		c.cancel(nil)
		for _, sub := range c.subs {
			c.remove(sub)
		}
	}()
	if err != nil {
		return err
	}
	if err = c.write(map[string]string{"type": "welcome"}); err != nil {
		return err
	}
	tick := time.NewTicker(period)
	defer tick.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return context.Cause(c.ctx)
		case now := <-tick.C:
			if conn.Check != nil {
				if err := conn.Check(c.ctx); err != nil {
					return err
				}
			}
			if err := c.write(map[string]any{"type": "ping", "message": now.Unix()}); err != nil {
				return err
			}
		case cmd := <-commands:
			if c.ctx.Err() != nil {
				return context.Cause(c.ctx)
			}
			if err := c.execute(conn, cmd); err != nil {
				return err
			}
		case e := <-c.events:
			if c.ctx.Err() != nil {
				return context.Cause(c.ctx)
			}
			if err := c.deliver(e); err != nil {
				return err
			}
		}
	}
}

type command struct {
	Command    string
	Identifier string
	Data       string
}

func (c *session) read(out chan<- command) {
	for {
		// The handler closes the socket on exit. A separate read lifetime lets
		// shutdown send its disconnect frame after canceling channel contexts.
		kind, data, err := c.ws.Read(context.Background())
		if err != nil {
			c.cancel(err)
			return
		}
		var cmd command
		if kind != websocket.MessageText || !utf8.Valid(data) || json.Unmarshal(data, &cmd) != nil || strings.TrimSpace(cmd.Identifier) == "" {
			c.cancel(errInvalid)
			return
		}
		select {
		case out <- cmd:
		case <-c.ctx.Done():
			return
		}
	}
}
