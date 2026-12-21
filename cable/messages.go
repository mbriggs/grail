package cable

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/assert"
)

//go:embed migrations/*/*.sql
var migrations embed.FS

func scripts(path string) fs.FS {
	f, err := fs.Sub(migrations, path)
	assert.That(err == nil, "embedded migration directory is missing")
	return f
}

// Migrations installs the retained PostgreSQL message log. Hub alone needs no tables.
func Migrations() fs.FS { return scripts("migrations/postgres") }

// SQLiteMigrations installs the SQLite message log and its position trigger.
func SQLiteMigrations() fs.FS { return scripts("migrations/sqlite") }

// Broadcast is one element of an atomic batch. Payloads are opaque bytes.
type Broadcast struct {
	Topic   string
	Payload []byte
}

// Message positions start at one and are local to a single topic.
type Message struct {
	Position int64
	Payload  []byte
}

// ErrGap means a requested position is missing or ahead of the current
// stream. Reload authoritative state before starting a new subscription.
var ErrGap = errors.New("cable: cursor outside retained history")

// A strict cutoff between two representable creation times includes the
// earlier one. Round up before the driver drops sub-unit precision.
func trimCutoff(before time.Time, unit time.Duration) time.Time {
	return before.Add(unit - 1).Truncate(unit)
}

func validateTopic(topic string) error {
	if topic == "" || len(topic) > 1024 || strings.IndexByte(topic, 0) >= 0 || !utf8.ValidString(topic) {
		return errors.New("cable: expected a nonempty UTF-8 topic up to 1024 bytes without NUL")
	}
	return nil
}

func validateRead(topic string, after int64, limit int) error {
	if after < 0 || limit < 1 {
		return errors.New("cable: invalid cursor or batch size")
	}
	return validateTopic(topic)
}

// A left join against the head distinguishes an idle stream from one whose
// entire history was trimmed, using the same statement snapshot.
type messageRows interface {
	Next() bool
	Scan(...any) error
	Err() error
}

func collect(rows messageRows, after int64, limit int) ([]Message, error) {
	var result readResult
	for rows.Next() {
		var head int64
		var position *int64
		var data []byte
		if err := rows.Scan(&head, &position, &data); err != nil {
			return nil, err
		}
		result.add(after, head, position, data)
		if result.err != nil {
			return nil, result.err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result.finish(after, limit)
	return result.messages, result.err
}

func collectMany(rows messageRows, cursors []cursor, limit int) ([]readResult, error) {
	results := make([]readResult, len(cursors))
	for rows.Next() {
		var index int
		var head int64
		var position *int64
		var data []byte
		if err := rows.Scan(&index, &head, &position, &data); err != nil {
			return nil, err
		}
		if index < 0 || index >= len(cursors) {
			return nil, ErrGap
		}
		results[index].add(cursors[index].after, head, position, data)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, c := range cursors {
		results[i].finish(c.after, limit)
	}
	return results, nil
}

func (r *readResult) add(after, head int64, position *int64, data []byte) {
	if r.err != nil {
		return
	}
	if head < after {
		r.err = ErrGap
		return
	}
	r.head = head
	if position == nil {
		return
	}
	if *position <= after || *position > head || *position != after+int64(len(r.messages))+1 {
		r.messages = nil
		r.err = ErrGap
	} else {
		r.messages = append(r.messages, Message{*position, data})

	}
}

// A trim can skip a locked prefix and remove the rest of a page.
// Check against the head from this same snapshot even when no later
// message remains to reveal the gap.
func (r *readResult) finish(after int64, limit int) {
	if int64(len(r.messages)) != min(r.head-after, int64(limit)) {
		r.messages = nil
		r.err = ErrGap
	}
}

// Reader exposes ordered history independently of the driver's connection type.
type Reader interface {
	Head(context.Context, string) (int64, error)
	Read(context.Context, string, int64, int) ([]Message, error)
}

// Stream polls committed message history. A Hub can wake a subscriber
// early on PostgreSQL or SQLite. Lost signals only delay delivery by one poll.
type Stream struct {
	Source       Reader
	Hub          *Hub
	PollInterval time.Duration
	BatchSize    int
}

// Subscription has a single consumer. Close may run concurrently with Next.
type Subscription struct {
	lifetime context.Context //nolint:containedctx // Cancel pending reads when this subscription ends.
	listener *Listener
	signals  <-chan struct{}
	stop     func()
	cancel   context.CancelFunc
	topic    string
	stream   Stream
	pending  []Message
	after    int64
	once     sync.Once
}

// Subscribe starts after the current committed head.
func (s Stream) Subscribe(ctx context.Context, topic string) (*Subscription, error) {
	return subscribe(ctx, s.Resume, topic)
}

func subscribe(ctx context.Context, resume func(string, int64) (*Subscription, error), topic string) (*Subscription, error) {
	sub, err := resume(topic, 0)
	if err != nil {
		return nil, err
	}
	sub.after, err = sub.stream.Source.Head(ctx, topic)
	if err == nil && sub.after < 0 {
		err = ErrGap
	}
	if err != nil {
		sub.Close()
		return nil, err
	}
	return sub, nil
}

func (s Stream) defaults() Stream {
	if s.PollInterval == 0 {
		s.PollInterval = 100 * time.Millisecond
	}
	if s.BatchSize == 0 {
		s.BatchSize = 64
	}
	return s
}

var ErrStream = errors.New("cable: invalid stream configuration")

// Check validates the polling configuration without reading history.
func (s Stream) Check() error {
	if s.Source == nil || s.PollInterval < 0 || s.BatchSize < 0 {
		return ErrStream
	}
	return nil
}

// Resume starts after a saved position. Pass zero to read from the beginning.
func (s Stream) Resume(topic string, after int64) (*Subscription, error) {
	if err := s.Check(); err != nil {
		return nil, err
	}
	s = s.defaults()
	if err := validateRead(topic, after, s.BatchSize); err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	sub := &Subscription{stream: s, topic: topic, after: after, lifetime: lifetime, cancel: cancel}
	if s.Hub != nil {
		sub.signals, sub.stop = s.Hub.Subscribe(topic)
	}
	return sub, nil
}

func (s *Subscription) Close() {
	s.once.Do(func() {
		s.cancel()
		if s.stop != nil {
			s.stop()
		}
	})
}

// Next advances only on delivery. A failed read can be retried on the same
// subscription. Save the position after processing a message to resume later.
func (s *Subscription) Next(ctx context.Context) (Message, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Message{}, err
		}
		select {
		case <-s.lifetime.Done():
			return Message{}, io.EOF
		default:
		}
		if len(s.pending) > 0 {
			return s.takePending(), nil
		}
		read, cancel := context.WithCancel(ctx)
		//nolint:contextcheck // Also cancel the caller's read when the subscription closes.
		stop := context.AfterFunc(s.lifetime, cancel)
		var batch []Message
		var err error
		if s.listener != nil {
			batch, err = s.listener.read(read, cursor{s.topic, s.after})
		} else {
			batch, err = s.stream.Source.Read(read, s.topic, s.after, s.stream.BatchSize)
		}
		stop()
		cancel()
		if s.lifetime.Err() != nil {
			return Message{}, io.EOF
		}
		if err != nil {
			return Message{}, err
		}
		if len(batch) > 0 {
			if err = s.queueBatch(batch); err != nil {
				return Message{}, err
			}
			continue
		}
		select {
		case <-s.lifetime.Done():
			return Message{}, io.EOF
		case <-ctx.Done():
			return Message{}, ctx.Err()
		case <-s.signals:
		case <-time.After(s.stream.PollInterval):
		}
	}
}

func (s *Subscription) takePending() Message {
	msg := s.pending[0]
	if s.listener != nil {
		msg.Payload = bytes.Clone(msg.Payload)
	} else {
		s.pending[0] = Message{}
	}
	s.pending = s.pending[1:]
	if len(s.pending) == 0 {
		s.pending = nil
	}
	previous := s.after
	s.after = msg.Position
	assert.That(s.after > previous && s.after-previous == 1, "cable: cursor did not advance")
	return msg
}

func (s *Subscription) queueBatch(batch []Message) error {
	last := s.after
	for _, msg := range batch {
		if msg.Position <= last || msg.Position-last != 1 {
			return ErrGap
		}
		last = msg.Position
	}
	// An external reader may reuse its slice after this call.
	s.pending = slices.Clone(batch)
	return nil
}
