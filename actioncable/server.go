// Package actioncable serves the Action Cable JSON protocol over WebSockets.
package actioncable

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/forwarded"
	"github.com/mbriggs/grail/report"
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

// Server is an HTTP handler. Configure it before serving. Each accepted
// socket authenticates once before the welcome frame, including reconnects.
type Server struct {
	// Listener supplies retained disconnect commands for authenticated Remote IDs.
	Listener *cable.Listener
	// AllowOrigin replaces the default same-origin check. Leave Origin unset
	// when using this predicate. It receives a single HTTP(S) origin.
	AllowOrigin func(string) bool
	Connect     func(*http.Request) (Connection, error) // Browser authentication.
	// ConnectNative opts in to requests with neither Origin nor Cookie.
	// Authenticate these clients independently, e.g. with bearer credentials.
	ConnectNative func(*http.Request) (Connection, error)
	// Logger overrides the log subscriber and writes transport diagnostics.
	// Without it, inherit request reporting or fall back to slog.Default.
	Logger *slog.Logger
	// OnError adds a synchronous report subscriber for each socket.
	// It may run concurrently and receives private errors and stacks.
	OnError          report.Subscriber
	drained          chan struct{}
	clients          map[*session]struct{}
	Origin           string        // Exact public HTTP(S) origin. Defaults to the request origin.
	Heartbeat        time.Duration // Defaults to three seconds.
	MaxSubscriptions int           // Defaults to 64 per connection.
	ReadLimit        int64         // Maximum bytes per command. Defaults to 32 KiB.
	ConnectTimeout   time.Duration // Defaults to ten seconds; Connect must honor its request context.
	MaxConnections   int           // Defaults to 1024, including authenticating sockets.
	// MaxPerIP is how many connections one IPv4 address or IPv6 /64 network can have. It
	// defaults to an eighth of MaxConnections, and at least one. Set it to MaxConnections
	// if most people share an address, as in an office. Without web.TrustProxies, everyone
	// behind a proxy shares the proxy's.
	MaxPerIP int
	from     map[string]int
	mu       sync.Mutex
	stopped  bool
}

// Connection is private to one socket. Check runs on heartbeats and,
// when Remote is set, once before welcome regardless of CheckInterval.
// Its context ends after ten seconds, and a failed check closes the socket.
// Close runs after every channel has stopped.
type Connection struct {
	Channels      map[string]Subscribe
	Check         func(context.Context) error
	Close         func()
	Remote        RemoteID      // Optional identity for private disconnect commands.
	CheckInterval time.Duration // Minimum between checks, starting at welcome. Zero checks every heartbeat.
}

// checkTimeout ends a check that waits for a silent database. The socket's loop runs it, so
// pings and other commands wait too. The browser then reconnects.
const checkTimeout = 10 * time.Second

// Only the socket loop schedules checks. A delayed heartbeat must not
// trigger a burst of catch-up queries.
func (c Connection) checkSession(ctx context.Context, last *time.Time) error {
	if c.Check == nil || time.Since(*last) < c.CheckInterval {
		return nil
	}
	*last = time.Now()
	return c.check(ctx)
}

func (c Connection) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(report.Scope(ctx), checkTimeout)
	defer cancel()
	err := c.Check(ctx)
	reportFailure(ctx, "check", err)
	return err
}

// The WebSocket library waits for a close acknowledgement even if the
// application is draining. Bound the handshake on the underlying transport.
type upgrade struct {
	http.ResponseWriter
	conn net.Conn
}

func (w *upgrade) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	w.conn = conn
	return conn, rw, err
}

const closeGrace = 250 * time.Millisecond

// OriginPatterns uses path.Match. Escape literal IPv6 brackets as well as
// glob operators after the exact public origin has been checked.
var quoteOrigin = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `*`, `\*`, `?`, `\?`)

func (s *Server) allows(origin string, r *http.Request) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	// Compare the whole field to exclude userinfo, paths and empty delimiters.
	if origin != u.Scheme+"://"+u.Host || strings.ContainsAny(u.Host, ",*") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
	}
	if s.AllowOrigin != nil {
		return s.AllowOrigin(origin)
	}
	if s.Origin != "" {
		return origin == s.Origin
	}
	return u.Host == r.Host && (u.Scheme == "https") == forwarded.IsHTTPS(r)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	connect, origin := s.connector(w, r)
	if connect == nil {
		return
	}
	ctx, cancel := context.WithCancelCause(s.reports(context.WithoutCancel(r.Context())))
	defer cancel(nil)
	c := &session{
		ctx: ctx, cancel: cancel, listener: s.Listener,
		subs:    make(map[string]*subscription),
		events:  make(chan event),
		max:     s.MaxSubscriptions,
		logger:  s.Logger,
		network: forwarded.Network(r),
	}
	if c.logger == nil {
		c.logger = slog.Default()
	}
	if c.max == 0 {
		c.max = 64
	}
	if !s.register(c) {
		http.Error(w, "Unavailable", http.StatusServiceUnavailable)
		return
	}
	defer s.unregister(c)
	up := &upgrade{ResponseWriter: w}
	ws, err := websocket.Accept(up, r, &websocket.AcceptOptions{Subprotocols: []string{Protocol}, OriginPatterns: []string{quoteOrigin.Replace(origin)}})
	if err != nil {
		return
	}
	// Keep the reader alive for the disconnect handshake. Close the
	// transport before joining it, and unregister only after it exits.
	var reader sync.WaitGroup
	defer reader.Wait()
	defer func() { c.logClose(ctx, ws.CloseNow()) }()
	if ws.Subprotocol() != Protocol {
		if setDeadlineErr := up.conn.SetDeadline(time.Now().Add(closeGrace)); setDeadlineErr == nil {
			c.logClose(ctx, ws.Close(websocket.StatusProtocolError, "expected "+Protocol))
		}
		return
	}
	limit := s.ReadLimit
	if limit == 0 {
		limit = 32 << 10
	}
	ws.SetReadLimit(limit)
	c.ws = ws
	// The peer can respond before a successful Write returns. Canceling
	// coder/websocket's write context then closes the entire socket. Bound
	// the in-flight write on the transport so a final disconnect can follow.
	stop := context.AfterFunc(ctx, func() {
		if setWriteDeadlineErr := up.conn.SetWriteDeadline(time.Now().Add(closeGrace)); setWriteDeadlineErr != nil {
			c.logClose(ctx, up.conn.Close())
		}
	})
	defer stop()
	period := s.Heartbeat
	if period == 0 {
		period = 3 * time.Second
	}
	commands := make(chan command)
	reader.Go(func() { c.read(ctx, commands) })
	c.probe = make(chan struct{})
	reader.Go(func() { c.monitorPongs(ctx, c.ws.Ping) })
	err = c.serve(r.WithContext(ctx), connect, s.connectTimeout(), period, commands)
	if err == nil || c.writeFailed || websocket.CloseStatus(err) != -1 {
		return
	}
	if errDeadline := up.conn.SetDeadline(time.Now().Add(closeGrace)); errDeadline == nil {
		c.disconnect(ctx, disconnectCause(err, context.Cause(ctx)))
	}
}

func (s *Server) connectTimeout() time.Duration {
	if s.ConnectTimeout == 0 {
		return 10 * time.Second
	}
	return s.ConnectTimeout
}

func disconnectCause(err, cause error) error {
	// A concurrent monitor failure cannot turn a terminal rejection into a retry.
	for _, e := range []error{err, cause} {
		if errors.Is(e, ErrUnauthorized) || errors.Is(e, errInvalid) || errors.Is(e, errStop) || errors.Is(e, errCallbackPanic) {
			return e
		}
	}
	if errors.Is(cause, errRestart) || errors.Is(cause, errRemote) {
		return cause
	}
	return err
}

func (s *Server) register(c *session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := s.MaxConnections
	if limit == 0 {
		limit = 1024
	}
	share := cmp.Or(s.MaxPerIP, max(1, limit/8))
	// Nothing tells the visitors behind a socket apart.
	if s.stopped || len(s.clients) >= limit || c.network != "" && s.from[c.network] >= share {
		return false
	}
	if s.clients == nil {
		s.clients, s.from = make(map[*session]struct{}), make(map[string]int)
	}
	s.clients[c] = struct{}{}
	s.from[c.network]++
	return true
}

func (s *Server) unregister(c *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.clients, c)
	assert.That(s.from[c.network] > 0, "actioncable: a connection left a network that has none")
	if s.from[c.network]--; s.from[c.network] == 0 {
		delete(s.from, c.network)
	}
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
	listener    *cable.Listener
	ctx         context.Context //nolint:containedctx // Session cancellation stops the socket reader and heartbeat together.
	logger      *slog.Logger
	probe       chan struct{}
	cancel      context.CancelCauseFunc
	ws          *websocket.Conn
	subs        map[string]*subscription
	events      chan event
	handoffs    atomic.Uint64 // odd while the sole reader waits for the event loop
	max         int
	writeFailed bool
	network     string // Counts toward Server.MaxPerIP. Empty if unknown.
}

func (c *session) write(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		reportFailure(report.Scope(c.ctx), "encode", err)
		return err
	}
	// A callback (including MarshalJSON) can outlive the session. Passing
	// an already canceled context to Write can close the underlying socket
	// before the final disconnect frame gets its own deadline.
	if cause := context.Cause(c.ctx); cause != nil {
		return cause
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), 5*time.Second)
	defer cancel()
	err = c.ws.Write(ctx, websocket.MessageText, data)
	c.writeFailed = err != nil
	return err
}

func (c *session) disconnect(parent context.Context, err error) {
	reason, reconnect := "remote", true
	switch {
	case errors.Is(err, errStop), errors.Is(err, errCallbackPanic):
		reconnect = false
	case errors.Is(err, ErrUnauthorized):
		reason, reconnect = "unauthorized", false
	case errors.Is(err, errInvalid):
		reason, reconnect = "invalid_request", false
	case errors.Is(err, errRestart):
		reason = "server_restart"
	}
	// Channel contexts have already stopped. Only the final protocol
	// notification gets a separate, bounded lifetime.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), closeGrace)
	defer cancel()
	data, _ := json.Marshal(map[string]any{"type": "disconnect", "reason": reason, "reconnect": reconnect})
	if writeErr := c.ws.Write(ctx, websocket.MessageText, data); writeErr != nil {
		c.logClose(ctx, writeErr)
		return
	}
	c.logClose(ctx, c.ws.Close(websocket.StatusNormalClosure, ""))
}

func (c *session) serve(r *http.Request, connect func(*http.Request) (Connection, error), timeout, period time.Duration, commands <-chan command) (err error) {
	// Include Connect and deferred Connection.Close in the same terminal
	// policy as channel cleanup and stream callbacks.
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			err = callbackPanic(c.ctx)
			c.cancel(err)
		}
	}()
	authCtx, cancel := context.WithTimeout(report.Scope(r.Context()), timeout)
	defer cancel()
	stop := context.AfterFunc(authCtx, func() {
		if errors.Is(authCtx.Err(), context.DeadlineExceeded) {
			c.cancel(context.DeadlineExceeded)
			c.logClose(authCtx, c.ws.CloseNow())
		}
	})
	defer stop()
	conn, err := connect(r.WithContext(authCtx))
	if conn.Close != nil {
		defer conn.Close()
	}
	var remote *cable.Subscription
	if err == nil && conn.Remote != "" {
		if c.listener == nil {
			return ErrConfiguration
		}
		remote, err = conn.Remote.Subscribe(authCtx, c.listener)
	}
	stop()
	if err == nil {
		err = authCtx.Err()
	}
	reportFailure(authCtx, "connect", err)
	cancel()
	if remote != nil {
		if err != nil {
			remote.Close()
		} else {
			stop := c.monitor(r.Context(), remote)
			defer stop()
		}
	}
	defer func() {
		c.cancel(nil)
		for _, sub := range c.subs {
			if failure := c.remove(sub); failure != nil {
				err = failure
			}
		}
	}()
	if err != nil {
		return err
	}
	// A disconnect issued after authentication but before Remote subscribed
	// is behind its cursor. Recheck while the monitor covers new commands.
	if remote != nil && conn.Check != nil {
		if err = conn.check(r.Context()); err != nil {
			return err
		}
	}
	//nolint:contextcheck // The socket owns c.ctx. The authentication deadline has already been canceled.
	return c.eventLoop(conn, period, commands)
}
func (c *session) eventLoop(conn Connection, period time.Duration, commands <-chan command) error {
	if err := c.write(map[string]string{"type": "welcome"}); err != nil {
		return err
	}
	checked := time.Now()
	tick := time.NewTicker(period)
	defer tick.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return context.Cause(c.ctx)
		case now := <-tick.C:
			if err := c.heartbeat(conn, &checked, now); err != nil {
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

func (c *session) heartbeat(conn Connection, checked *time.Time, now time.Time) error {
	if cause := context.Cause(c.ctx); cause != nil {
		return cause
	}
	if err := conn.checkSession(c.ctx, checked); err != nil {
		return err
	}
	if err := c.write(map[string]any{"type": "ping", "message": now.Unix()}); err != nil {
		return err
	}
	select {
	case c.probe <- struct{}{}:
	default: // A previous probe is still outstanding.
	}
	return nil
}

// Waiting for a pong in the event loop can block the reader handing off
// the command immediately ahead of it. Keep one probe in flight and allow
// the final disconnect frame to use the socket during shutdown.
func (c *session) monitorPongs(parent context.Context, ping func(context.Context) error) {
	for {
		select {
		case <-parent.Done():
			return
		case <-c.probe:
			if parent.Err() != nil {
				return
			}
			before := c.handoffs.Load()
			if before%2 != 0 {
				continue
			}
			ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
			err := ping(ctx)
			cancel()
			// Read processes control frames. A command handed off during this
			// probe can delay its pong. Require a full idle timeout before closing.
			if errors.Is(err, context.DeadlineExceeded) && c.handoffs.Load() != before {
				continue
			}
			if err != nil {
				c.cancel(err)
				return
			}
		}
	}
}

type command struct {
	Command    string `json:"command"`
	Identifier string `json:"identifier"`
	Data       string `json:"data"`
}

func decodeCommand(kind websocket.MessageType, data []byte) (command, bool) {
	var cmd command
	if kind != websocket.MessageText || json.Unmarshal(data, &cmd) != nil || strings.TrimSpace(cmd.Identifier) == "" {
		return command{}, false
	}
	return cmd, true
}

func (c *session) read(ctx context.Context, out chan<- command) {
	reader := context.WithoutCancel(ctx)
	//grail:loop daemon
	for {
		// The handler closes the socket on exit. A separate read lifetime lets
		// shutdown send its disconnect frame after canceling channel contexts.
		kind, data, err := c.ws.Read(reader)
		if err != nil {
			c.cancel(err)
			return
		}
		cmd, ok := decodeCommand(kind, data)
		if !ok {
			c.cancel(errInvalid)
			return
		}
		if !c.forward(ctx, out, cmd) {
			return
		}
	}
}

// The socket reader owns this sequence. Observers only load it.
func handoff(sequence uint64, begin bool) uint64 {
	assert.Equal(sequence%2 == 0, begin, "actioncable: invalid handoff phase")
	return sequence + 1
}

func (c *session) forward(ctx context.Context, out chan<- command, cmd command) bool {
	before := c.handoffs.Load()
	active := handoff(before, true)
	c.handoffs.Store(active)
	defer func() { c.handoffs.Store(handoff(c.handoffs.Load(), false)) }()
	select {
	case out <- cmd:
		return true
	case <-ctx.Done():
		return false
	}
}

var ErrConfiguration = errors.New("actioncable: invalid server configuration")

// Check validates static settings without invoking a connection callback.
func (s *Server) Check() error {
	if s == nil || s.Connect == nil && s.ConnectNative == nil || s.Heartbeat < 0 || s.MaxSubscriptions < 0 || s.ReadLimit < 0 || s.MaxConnections < 0 || s.MaxPerIP < 0 || s.ConnectTimeout < 0 {
		return ErrConfiguration
	}
	if s.Listener != nil && s.Listener.Check() != nil {
		return ErrConfiguration
	}
	if s.Origin != "" && (s.AllowOrigin != nil || !s.allows(s.Origin, nil)) {
		return ErrConfiguration
	}
	return nil
}

func (s *Server) connector(w http.ResponseWriter, r *http.Request) (func(*http.Request) (Connection, error), string) {
	if s.Check() != nil {
		http.Error(w, "Unavailable", http.StatusServiceUnavailable)
		return nil, ""
	}
	connect := s.Connect
	var origin string
	switch origins := r.Header.Values("Origin"); {
	case len(origins) == 1 && s.allows(origins[0], r):
		origin = origins[0]
	case len(origins) == 0 && s.ConnectNative != nil && len(r.Header.Values("Cookie")) == 0:
		connect = s.ConnectNative
	default:
		http.Error(w, "Forbidden", http.StatusForbidden)
		return nil, ""
	}
	if connect == nil {
		http.Error(w, "Unavailable", http.StatusServiceUnavailable)
		return nil, ""
	}
	return connect, origin
}
