package cable

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// Listener shares polling across concurrent Next calls. A listener owns
// no database connections. Use a pool that sees commits from other sessions.
// Set Source before first use and do not copy the listener once started.
// Polling stops when the last reader leaves.
type Listener struct {
	Source       Reader
	Hub          *Hub
	db           batchReader
	waiting      map[cursor]*poll
	ready        map[*poll]struct{}
	wake         chan struct{}
	PollInterval time.Duration
	BatchSize    int
	mu           sync.Mutex
	running      bool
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

// Called with l.mu held when the first reader arrives.
func (l *Listener) init() {
	if l.waiting != nil {
		return
	}
	l.waiting = make(map[cursor]*poll)
	l.ready = make(map[*poll]struct{})
	l.wake = make(chan struct{}, 1)
	// Never bypass Read on a wrapper that embeds a native log.
	switch db := l.Source.(type) {
	case Log, *Log, EncryptedLog, *EncryptedLog:
		l.db = db.(batchReader)
	}
}

func (l *Listener) batchSize() int {
	if l.BatchSize == 0 {
		return 64
	}
	return l.BatchSize
}

func (l *Listener) interval() time.Duration {
	if l.PollInterval == 0 {
		return 100 * time.Millisecond
	}
	return l.PollInterval
}

var errListener = errors.New("cable: invalid listener configuration")

// Check validates the listener configuration without reading history.
func (l *Listener) Check() error {
	if l == nil || l.Source == nil || l.BatchSize < 0 || l.PollInterval < 0 {
		return errListener
	}
	return nil
}

// Subscribe starts after the topic's current committed head.
func (l *Listener) Subscribe(ctx context.Context, topic string) (*Subscription, error) {
	sub, err := l.Resume(topic, 0)
	if err != nil {
		return nil, err
	}
	sub.after, err = l.Source.Head(ctx, topic)
	if err == nil && sub.after < 0 {
		err = ErrGap
	}
	if err != nil {
		sub.Close()
		return nil, err
	}
	return sub, nil
}

// Resume starts after the last position the caller successfully processed.
// Pass zero to read from the beginning. If required history has expired or
// the position is ahead of the stream, [Subscription.Next] returns [ErrGap].
// Reload authoritative state before starting a new subscription.
func (l *Listener) Resume(topic string, after int64) (*Subscription, error) {
	if err := l.Check(); err != nil {
		return nil, err
	}
	if err := validateRead(topic, after, l.batchSize()); err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	return &Subscription{listener: l, topic: topic, after: after, lifetime: lifetime, cancel: cancel}, nil
}

func (l *Listener) read(ctx context.Context, c cursor) ([]Message, error) {
	l.mu.Lock()
	l.init()
	p := l.waiting[c]
	if p == nil {
		p = &poll{cursor: c, done: make(chan struct{})}
		l.waiting[c] = p
		l.ready[p] = struct{}{}
		if l.Hub != nil {
			p.listener = l
			l.Hub.add(hubTarget{poll: p}, c.topic)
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
	if l.Hub != nil {
		l.Hub.remove(hubTarget{poll: p}, p.topic)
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
			fallback = time.After(l.interval())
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

func (l *Listener) changed(db Log, due []*poll) []*poll {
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
		results, err = l.db.readMany(ctx, cursors, l.batchSize())
	} else {
		c := cursors[0]
		messages, readErr := l.Source.Read(ctx, c.topic, c.after, l.batchSize())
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
