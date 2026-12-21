package cable

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Listener shares polling across concurrent Next calls. A listener owns
// no database connections. Use a pool that sees commits from other sessions.
type Listener struct {
	db      batchReader
	hub     *Hub
	waiting map[cursor]*poll
	ready   map[*poll]struct{}
	wake    chan struct{}
	stream  Stream
	mu      sync.Mutex
	running bool
}

type cursor struct {
	topic string
	after int64
}

type readResult struct {
	err      error
	messages []Message
	head     int64
}

type poll struct {
	done     chan struct{}
	listener *Listener
	batch    *readBatch
	cursor
	result  readResult
	readers int
}

type readBatch struct {
	cancel context.CancelFunc
	active int
}

// Shared creates one polling group. Reuse it for subscriptions to all
// topics on this stream. Polling stops when no Next calls are waiting.
func (s Stream) Shared() *Listener {
	hub := s.Hub
	s.Hub = nil
	l := &Listener{
		stream: s.defaults(), hub: hub,
		waiting: make(map[cursor]*poll),
		ready:   make(map[*poll]struct{}),
		wake:    make(chan struct{}, 1),
	}
	// Wrappers may transform or authorize each Read. Never bypass them
	// through a promoted method on an embedded backend.
	switch db := s.Source.(type) {
	case EncryptedLog:
		l.db = db
	case *EncryptedLog:
		l.db = db
	default:
		l.db = postgresReader(db)
	case SQLite:
		l.db = db
	case *SQLite:
		l.db = db
	}
	return l
}

// Subscribe starts after the topic's current committed head. Use [Listener.Resume]
// to replay messages from a saved position.
func (l *Listener) Subscribe(ctx context.Context, topic string) (*Subscription, error) {
	return subscribe(ctx, l.Resume, topic)
}

// Resume starts after the last position the caller successfully processed.
// Pass zero to read from the beginning. If required history has expired or
// the position is ahead of the stream, [Subscription.Next] returns [ErrGap].
// Reload authoritative state before starting a new subscription.
func (l *Listener) Resume(topic string, after int64) (*Subscription, error) {
	sub, err := l.stream.Resume(topic, after)
	if err != nil {
		return nil, err
	}
	sub.listener = l
	return sub, nil
}

func (l *Listener) read(ctx context.Context, c cursor) ([]Message, error) {
	l.mu.Lock()
	p := l.waiting[c]
	if p == nil {
		p = &poll{cursor: c, done: make(chan struct{})}
		l.waiting[c] = p
		l.ready[p] = struct{}{}
		if l.hub != nil {
			p.listener = l
			l.hub.add(hubTarget{poll: p}, c.topic)
		}
		if !l.running {
			l.running = true
			//nolint:contextcheck // The shared poll outlives any one caller and stops with its last reader.
			go l.run()
		} else {
			l.signal()
		}
	}
	p.readers++
	l.mu.Unlock()
	select {
	case <-p.done:
		return p.result.messages, p.result.err
	case <-ctx.Done():
		l.cancelWait(c, p)
		return nil, ctx.Err()
	}
}

func (l *Listener) cancelWait(c cursor, p *poll) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p.readers--
	if p.readers != 0 || l.waiting[c] != p {
		return
	}
	l.remove(p)
	if p.batch != nil {
		p.batch.active--
		if p.batch.active == 0 {
			p.batch.cancel()
		}
	}
	if len(l.waiting) == 0 {
		l.signal()
	}
}

func (l *Listener) remove(p *poll) {
	delete(l.waiting, p.cursor)
	delete(l.ready, p)
	if l.hub != nil {
		l.hub.remove(hubTarget{poll: p}, p.topic)
	}
	close(p.done)
}

func (l *Listener) signal() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// A signal during a query requests a fresh snapshot. A late signal for
// a canceled query must not reschedule its replacement at the same cursor.
func (l *Listener) notify(p *poll) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.waiting[p.cursor] == p {
		l.ready[p] = struct{}{}
		l.signal()
	}
}

func (l *Listener) run() {
	var fallback <-chan time.Time
	//grail:loop daemon
	for {
		l.mu.Lock()
		if len(l.waiting) == 0 {
			l.running = false
			l.mu.Unlock()
			return
		}
		due := make([]*poll, 0, len(l.ready))
		for p := range l.ready {
			due = append(due, p)
		}
		l.mu.Unlock()
		l.sweep(due)
		// Rest after a full sweep, even when queries outlast the interval.
		// Targeted wakeups must not postpone polling the other topics.
		if fallback == nil {
			fallback = time.After(l.stream.PollInterval)
		}
		select {
		case <-l.wake:
		case <-fallback:
			fallback = nil
			l.mu.Lock()
			for _, p := range l.waiting {
				l.ready[p] = struct{}{}
			}
			l.mu.Unlock()
		}
	}
}

type batchReader interface {
	readMany(context.Context, []cursor, int) ([]readResult, error)
}

// Bound payloads to the usual 64 cursors per read. A larger group of
// SQLite cursors can first check just the heads, with no message data.
func (l *Listener) sweep(due []*poll) {
	const page = 64
	size := 1
	if l.db != nil {
		size = page
	}
	for group := range slices.Chunk(due, 1024) {
		if len(group) > page {
			if db, ok := sqliteReader(l.db); ok {
				group = l.changed(db, group)
			}
		}
		for rows := range slices.Chunk(group, size) {
			l.query(rows)
		}
	}
}

func (l *Listener) changed(db SQLite, due []*poll) []*poll {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	active, cursors := l.begin(due, cancel)
	if len(active) == 0 {
		return nil
	}
	heads, err := db.heads(ctx, cursors)
	l.finish(active, nil, err)
	if err != nil {
		return nil
	}
	changed := active[:0]
	for i, head := range heads {
		// A cursor ahead of the log also needs a read to report ErrGap.
		if head != cursors[i].after {
			changed = append(changed, active[i])
		}
	}
	return changed
}

// Each batch outlives individual callers. Cancel it when the last
// interested reader leaves, including during a blocked database call.
func (l *Listener) begin(due []*poll, cancel context.CancelFunc) ([]*poll, []cursor) {
	batch := &readBatch{cancel: cancel}
	l.mu.Lock()
	defer l.mu.Unlock()
	active := due[:0]
	cursors := make([]cursor, 0, len(due))
	for _, p := range due {
		if l.waiting[p.cursor] != p {
			continue
		}
		delete(l.ready, p)
		p.batch = batch
		active = append(active, p)
		cursors = append(cursors, p.cursor)
	}
	batch.active = len(active)
	return active, cursors
}

func (l *Listener) query(due []*poll) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	active, cursors := l.begin(due, cancel)
	if len(active) == 0 {
		return
	}

	var results []readResult
	var err error
	if len(active) > 1 {
		results, err = l.db.readMany(ctx, cursors, l.stream.BatchSize)
	} else {
		c := cursors[0]
		messages, readErr := l.stream.Source.Read(ctx, c.topic, c.after, l.stream.BatchSize)
		results = []readResult{{messages: messages, err: readErr}}
	}
	l.finish(active, results, err)
}

func (l *Listener) finish(active []*poll, results []readResult, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, p := range active {
		if l.waiting[p.cursor] != p {
			continue
		}
		p.batch = nil
		if err != nil {
			p.result.err = err
		} else if results != nil {
			p.result = results[i]
		}
		if p.result.err != nil || len(p.result.messages) > 0 {
			l.remove(p)
		}
	}
	if len(l.waiting) == 0 {
		l.signal()
	}
}
