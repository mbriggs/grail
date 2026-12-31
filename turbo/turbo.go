// Package turbo sends HTML changes to open pages over Action Cable, using the
// Turbo client's own stream element.
//
// An application builds one Streams value and declares each stream on it.
// A page subscribes with TurboStreamFrom. A write broadcasts through the stream
// in its transaction, so pages see a change only if it commits.
package turbo

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

// MaxBroadcast bounds one change, including its Turbo element. Rendering stops
// there. It extends the write transaction, so send rows rather than pages.
const MaxBroadcast = 64 << 10

const maxTopic = 1024 // The limit in cable.

// Config supplies what every stream shares. V identifies a signed-in visitor,
// for example by user ID.
type Config[V any] struct {
	DB record.DB
	// Session reads the visitor's credential from the WebSocket request. Pass
	// web.SessionCookie.Token. The value is untrusted until Check accepts it.
	Session func(*http.Request) string
	// Check finds the signed-in visitor. It runs before each private delivery
	// and regularly on an idle connection. Return actioncable.ErrUnauthorized
	// after sign-out.
	Check func(ctx context.Context, credential string) (V, error)
	// Secret signs stream names. Use SECRET_KEY_BASE, at least 32 bytes. Previous
	// secrets keep pages working that were opened before a change of secret.
	Secret   string
	Previous []string
	// CheckInterval separates checks on an idle connection. Defaults to a minute.
	CheckInterval time.Duration
	// MaxConnections and MaxPerIP limit open pages, in total and for one address or IPv6
	// /64 network. They default to 1024 and an eighth of the total. Raise MaxPerIP if
	// most people share an address, as in an office.
	MaxConnections, MaxPerIP int
}

// Streams owns the application's streams and serves their WebSocket.
type Streams[V any] struct {
	server   *actioncable.Server
	hub      *cable.Hub
	listener *cable.Listener
	names    *signed.Verifier[name]
	streams  map[string]subscriber[V]
	config   Config[V]
	mu       sync.RWMutex
}

// The bundled Turbo client asks for this channel.
const channelName = "Turbo::StreamsChannel"

// name is what a page's signed stream name contains.
type name struct {
	Stream string         `json:"s"`
	Key    jsontext.Value `json:"k"`
}

func (n name) topic() string { return "turbo:" + n.Stream + ":" + string(n.Key) }

type subscriber[V any] struct {
	// allow decodes the key again. A valid signature only proves that this
	// application once offered the name.
	allow   func(context.Context, V, jsontext.Value) (bool, error)
	private bool
}

// New prepares the streams. Declare them with Public and Private.
func New[V any](config Config[V]) (*Streams[V], error) {
	// Only the last key signs.
	var keys [][]byte
	for _, secret := range append(slices.Clone(config.Previous), config.Secret) {
		key, err := signed.DeriveKey([]byte(secret), "grail turbo streams")
		if err != nil {
			return nil, fmt.Errorf("turbo: set SECRET_KEY_BASE: %w", err)
		}
		keys = append(keys, key)
	}
	names, err := signed.New[name]("turbo stream name", keys...)
	if err != nil {
		return nil, err
	}
	config.CheckInterval = cmp.Or(config.CheckInterval, time.Minute)
	hub := new(cable.Hub)
	s := &Streams[V]{
		config: config, names: names, hub: hub, streams: map[string]subscriber[V]{},
		listener: &cable.Listener{Source: cable.Log{DB: config.DB}, Hub: hub},
	}
	s.server = &actioncable.Server{Connect: s.connect, MaxConnections: config.MaxConnections, MaxPerIP: config.MaxPerIP}
	if err := s.server.Check(); err != nil {
		return nil, fmt.Errorf("turbo: a limit is negative: %w", err)
	}
	return s, nil
}

var streamName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func (s *Streams[V]) declare[K comparable](stream string, private bool, allow func(context.Context, V, K) (bool, error)) (Stream[K], error) {
	if !streamName.MatchString(stream) {
		return Stream[K]{}, fmt.Errorf("turbo: invalid stream name %q", stream)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.streams[stream]; ok {
		return Stream[K]{}, fmt.Errorf("turbo: stream %q is declared twice", stream)
	}
	s.streams[stream] = subscriber[V]{private: private, allow: func(ctx context.Context, visitor V, raw jsontext.Value) (bool, error) {
		var key K
		if err := json.Unmarshal(raw, &key); err != nil {
			return false, nil //nolint:nilerr // An earlier version of the application signed this key.
		}
		return allow(ctx, visitor, key)
	}}
	return Stream[K]{name: stream, hub: s.hub, names: s.names}, nil
}

// Public declares a stream that anyone with the page may read, including after
// signing out.
func (s *Streams[V]) Public[K comparable](stream string) (Stream[K], error) {
	return s.declare(stream, false, func(context.Context, V, K) (bool, error) { return true, nil })
}

// Private declares a stream with an access rule. Allow receives the visitor
// that Check found. Both run when a page subscribes and before every delivery,
// so removing someone takes effect at the next change. Return false for a
// record that no longer exists. An error is a failure of the rule itself: it is
// reported and the page reconnects to try again.
func (s *Streams[V]) Private[K comparable](stream string, allow func(ctx context.Context, visitor V, key K) (bool, error)) (Stream[K], error) {
	if s.config.Check == nil || allow == nil {
		return Stream[K]{}, fmt.Errorf("turbo: private stream %q needs Config.Check and an access rule", stream)
	}
	return s.declare(stream, true, allow)
}

// ServeHTTP accepts the WebSocket. Mount it on GET /cable. Under web.Serve,
// open pages are told to reconnect elsewhere when the server stops.
func (s *Streams[V]) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	web.OnShutdown(r.Context(), s, s.server.Shutdown)
	s.server.ServeHTTP(w, r)
}

// Shutdown closes open pages' connections and waits for them. web.Serve does
// this itself. Call it from a test or another server.
func (s *Streams[V]) Shutdown(ctx context.Context) error { return s.server.Shutdown(ctx) }

func (s *Streams[V]) connect(r *http.Request) (actioncable.Connection, error) {
	v := &visit[V]{streams: s}
	if s.config.Session != nil {
		v.credential = s.config.Session(r)
	}
	return actioncable.Connection{
		Channels:      map[string]actioncable.Subscribe{channelName: v.subscribe},
		Check:         v.check,
		CheckInterval: s.config.CheckInterval,
	}, nil
}

// visit is one open connection.
type visit[V any] struct {
	streams    *Streams[V]
	credential string
	private    atomic.Int64
}

// Someone who only reads public streams need not be signed in.
func (v *visit[V]) check(ctx context.Context) error {
	if v.private.Load() == 0 {
		return nil
	}
	_, err := v.streams.config.Check(ctx, v.credential)
	return err
}

func (v *visit[V]) subscribe(ctx context.Context, params jsontext.Value) (actioncable.Channel, error) {
	var request struct {
		Name string `json:"signed_stream_name"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return actioncable.Channel{}, actioncable.ErrReject
	}
	n, err := v.streams.names.Verify(request.Name)
	v.streams.mu.RLock()
	stream, ok := v.streams.streams[n.Stream]
	v.streams.mu.RUnlock()
	if err != nil || !ok {
		return actioncable.Channel{}, actioncable.ErrReject
	}
	channel, err := actioncable.Forward[string](ctx, v.streams.listener, n.topic(), func(ctx context.Context) error {
		return v.authorize(ctx, stream, n.Key)
	})
	if err != nil || !stream.private {
		return channel, err
	}
	v.private.Add(1)
	end := channel.Close
	channel.Close = func() { v.private.Add(-1); end() }
	return channel, nil
}

func (v *visit[V]) authorize(ctx context.Context, stream subscriber[V], key jsontext.Value) error {
	var visitor V
	if stream.private {
		var err error
		if visitor, err = v.streams.config.Check(ctx, v.credential); err != nil {
			return err
		}
	}
	allowed, err := stream.allow(ctx, visitor, key)
	if err == nil && !allowed {
		err = actioncable.ErrReject
	}
	return err
}

// Stream is one declared kind of update. The key chooses its audience, such as
// the product whose page is open.
type Stream[K comparable] struct {
	hub   *cable.Hub
	names *signed.Verifier[name]
	name  string
}

// For selects the pages that show one key. The key must survive JSON, or two
// audiences could share a topic. A struct with unexported fields does not.
func (s Stream[K]) For(key K) Audience {
	a := Audience{hub: s.hub, names: s.names, name: name{Stream: s.name}}
	raw, err := json.Marshal(key, json.Deterministic(true))
	if err != nil {
		a.err = fmt.Errorf("turbo: key for stream %q: %w", s.name, err)
		return a
	}
	var back K
	if err := json.Unmarshal(raw, &back); err != nil || back != key {
		a.err = fmt.Errorf("turbo: key %s for stream %q loses data as JSON", raw, s.name)
	}
	a.name.Key = raw
	if len(a.name.topic()) > maxTopic {
		a.err = fmt.Errorf("turbo: key for stream %q is too long", s.name)
	}
	return a
}

// Audience is every page open on one key of a stream.
type Audience struct {
	hub   *cable.Hub
	names *signed.Verifier[name]
	err   error
	name  name
}

// SignedStream identifies the audience to TurboStreamFrom. The name has no
// deadline, because a page keeps it through sleep and reconnection. It grants
// no access: a private stream applies its rule each time.
func (a Audience) SignedStream() (channel, signedName string, err error) {
	if err = a.valid(); err != nil {
		return "", "", err
	}
	signedName, err = a.names.SignURL(a.name, time.Time{})
	return channelName, signedName, err
}

// Append adds a rendered view after the last child of the element with the
// target ID. Like every change here, it reaches pages only if tx commits.
//
// The view's helper cannot hold a request, so the HTML cannot pick up one
// visitor's token. Keep data that only some of the audience may see out of data.
func (a Audience) Append[H, D any](ctx context.Context, tx record.Tx, from web.PinnedViews, target string, v web.View[H, D], data D) error {
	return a.render(ctx, tx, "append", from, target, v, data)
}

// Prepend adds a rendered view before the first child of the target.
func (a Audience) Prepend[H, D any](ctx context.Context, tx record.Tx, from web.PinnedViews, target string, v web.View[H, D], data D) error {
	return a.render(ctx, tx, "prepend", from, target, v, data)
}

// Before adds a rendered view ahead of the target.
func (a Audience) Before[H, D any](ctx context.Context, tx record.Tx, from web.PinnedViews, target string, v web.View[H, D], data D) error {
	return a.render(ctx, tx, "before", from, target, v, data)
}

// After adds a rendered view behind the target.
func (a Audience) After[H, D any](ctx context.Context, tx record.Tx, from web.PinnedViews, target string, v web.View[H, D], data D) error {
	return a.render(ctx, tx, "after", from, target, v, data)
}

// Replace swaps the target itself for a rendered view.
func (a Audience) Replace[H, D any](ctx context.Context, tx record.Tx, from web.PinnedViews, target string, v web.View[H, D], data D) error {
	return a.render(ctx, tx, "replace", from, target, v, data)
}

// Update swaps the content of the target and keeps the element.
func (a Audience) Update[H, D any](ctx context.Context, tx record.Tx, from web.PinnedViews, target string, v web.View[H, D], data D) error {
	return a.render(ctx, tx, "update", from, target, v, data)
}

// Remove deletes the target from open pages.
func (a Audience) Remove(ctx context.Context, tx record.Tx, target string) error {
	return a.send(ctx, tx, "remove", target, nil)
}

// Reload makes open pages fetch the frame again, each with its reader's own
// session. Use it when readers see different things, such as a form or a
// redirect once the work is done. Every reload costs one page request per open
// page. Name the same frame in refresh: on TurboStreamFrom.
func (a Audience) Reload(ctx context.Context, tx record.Tx, frame string) error {
	return a.send(ctx, tx, "reload", frame, nil)
}

func (a Audience) valid() error {
	if a.names == nil {
		return errors.New("turbo: declare the stream with Public or Private")
	}
	return a.err
}

func (a Audience) render[H, D any](ctx context.Context, tx record.Tx, action string, from web.PinnedViews, target string, v web.View[H, D], data D) error {
	return a.send(ctx, tx, action, target, func(w io.Writer) error {
		if _, err := io.WriteString(w, "<template>"); err != nil {
			return err
		}
		if err := view.ExecuteShared(w, from, v, data); err != nil {
			return err
		}
		_, err := io.WriteString(w, "</template>")
		return err
	})
}

func (a Audience) send(ctx context.Context, tx record.Tx, action, target string, body func(io.Writer) error) error {
	if err := a.valid(); err != nil {
		return err
	}
	if tx == nil || target == "" {
		return fmt.Errorf("turbo: %s needs a transaction and a target ID", action)
	}
	var out limited
	_, err := fmt.Fprintf(&out, `<turbo-stream action="%s" target="%s">`, action, template.HTMLEscapeString(target))
	if err == nil && body != nil {
		err = body(&out)
	}
	if err == nil {
		_, err = io.WriteString(&out, "</turbo-stream>")
	}
	if err == nil && !utf8.Valid(out.buf.Bytes()) {
		err = errors.New("the text isn't valid UTF-8") // Browsers couldn't be sent it.
	}
	if err != nil {
		return fmt.Errorf("turbo: %s on %.80q: %w", action, target, err)
	}
	_, err = cable.Log{DB: tx, Hub: a.hub}.Broadcast(ctx, a.name.topic(), out.buf.Bytes())
	return err
}

// limited stops a render at the limit instead of measuring it afterwards.
type limited struct{ buf bytes.Buffer }

func (l *limited) Write(p []byte) (int, error) {
	if l.buf.Len()+len(p) > MaxBroadcast {
		return 0, fmt.Errorf("over the limit of %d bytes", MaxBroadcast)
	}
	return l.buf.Write(p)
}
