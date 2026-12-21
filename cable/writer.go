package cable

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"
)

var (
	ErrStopped = errors.New("cable: writer stopped")
	ErrFull    = errors.New("cable: writer queue full")
)

// BatchStore must support concurrent writes and trimming when retention is enabled.
// Use an independent database pool, never an application transaction.
type BatchStore interface {
	BroadcastBatch(context.Context, []Broadcast) error
	Trim(context.Context, time.Time, int) (int64, error)
}

type WriterOptions struct {
	// OnError receives every asynchronous error. It may run concurrently.
	// Do not wait for the writer to close inside the callback.
	OnError   func(error)
	BatchSize int
	Delay     time.Duration
	QueueSize int
	Timeout   time.Duration
	// Retention enables background trimming. Zero preserves history.
	Retention time.Duration
	TrimBatch int
}

// Writer batches accepted broadcasts in a background goroutine. Enqueue
// acknowledges a memory copy. Use BroadcastBatch for durable acknowledgement.
type Writer struct {
	drainUntil time.Time // nonzero once Close stops admission
	store      BatchStore
	firstErr   error
	queue      chan Broadcast
	done       chan struct{}
	options    WriterOptions
	mu         sync.Mutex
}

func NewWriter(store BatchStore, options WriterOptions) (*Writer, error) {
	if store == nil || options.BatchSize < 0 || options.Delay < 0 || options.QueueSize < 0 || options.Timeout < 0 || options.Retention < 0 || options.TrimBatch < 0 {
		return nil, errors.New("cable: invalid writer configuration")
	}
	if options.BatchSize == 0 {
		options.BatchSize = 4
	}
	if options.QueueSize == 0 {
		options.QueueSize = 256
	}
	if options.Delay == 0 {
		options.Delay = time.Millisecond
	}
	if options.Timeout == 0 {
		options.Timeout = 10 * time.Second
	}
	if options.TrimBatch == 0 {
		options.TrimBatch = 100
	}
	w := &Writer{store: store, options: options, queue: make(chan Broadcast, options.QueueSize), done: make(chan struct{})}
	go w.run()
	return w, nil
}

// Enqueue copies the payload. ErrFull means no message was accepted.
func (w *Writer) Enqueue(topic string, payload []byte) error {
	if err := validateTopic(topic); err != nil {
		return err
	}
	if store, ok := w.store.(interface{ validateSize(int) error }); ok {
		if err := store.validateSize(len(payload)); err != nil {
			return err
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.drainUntil.IsZero() {
		return ErrStopped
	}
	if len(w.queue) == cap(w.queue) {
		return ErrFull
	}
	w.queue <- Broadcast{Topic: topic, Payload: bytes.Clone(payload)}
	return nil
}

// Close rejects future messages and drains accepted batches. Background
// writes and trims share one final Timeout from the first Close, then skip the backlog.
// A canceled wait leaves the drain running. Subsequent Close calls can wait
// again and retrieve the first asynchronous failure.
func (w *Writer) Close(ctx context.Context) error {
	w.mu.Lock()
	if w.drainUntil.IsZero() {
		w.drainUntil = time.Now().Add(w.options.Timeout)
		close(w.queue)
	}
	w.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return w.firstErr
	}
}

func (w *Writer) report(err error) {
	w.mu.Lock()
	if w.firstErr == nil {
		w.firstErr = err
	}
	w.mu.Unlock()
	if w.options.OnError != nil {
		w.options.OnError(err)
	}
}

func (w *Writer) trim(ctx context.Context) error {
	age, limit := w.options.Retention, w.options.TrimBatch
	if store, ok := w.store.(interface {
		TrimOlderThan(context.Context, time.Duration, int) (int64, error)
	}); ok {
		_, err := store.TrimOlderThan(ctx, age, limit)
		return err
	}
	_, err := w.store.Trim(ctx, time.Now().Add(-age), limit)
	return err
}

// Compute each operation deadline under the same lock as admission. Once
// Close starts, neither a flush nor a trim can extend the drain window.
func (w *Writer) deadline() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.drainUntil.IsZero() {
		return time.Now().Add(w.options.Timeout)
	}
	return w.drainUntil
}

func (w *Writer) runTrims(trims <-chan struct{}) {
	//grail:loop daemon
	for range trims {
		ctx, cancel := context.WithDeadline(context.Background(), w.deadline())
		if ctx.Err() != nil {
			cancel()
			return
		}
		err := w.trim(ctx)
		cancel()
		if err != nil {
			w.report(err)
		}
	}
}

func (w *Writer) run() {
	defer close(w.done)
	var trims chan struct{}
	if w.options.Retention > 0 {
		trims = make(chan struct{}, 100)
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.runTrims(trims)
		}()
		defer func() { close(trims); <-done }()
	}
	budget := 0
	//grail:loop daemon
	for first := range w.queue {
		batch := w.collect(first)
		ctx, cancel := context.WithDeadline(context.Background(), w.deadline())
		var err error
		if ctx.Err() != nil {
			err = ctx.Err()
		} else {
			err = w.store.BroadcastBatch(ctx, batch)
		}
		cancel()
		if err != nil {
			w.report(err)
			continue
		}
		if trims == nil {
			continue
		}
		// Aim to trim twice as many expired messages as successful writes.
		// Drop excess maintenance work if trimming falls behind.
		budget += 2 * len(batch)
		for budget >= w.options.TrimBatch {
			budget -= w.options.TrimBatch
			select {
			case trims <- struct{}{}:
			default:
			}
		}
	}
}

func (w *Writer) collect(first Broadcast) []Broadcast {
	batch := []Broadcast{first}
	if w.options.BatchSize == 1 {
		return batch
	}
	timer := time.NewTimer(w.options.Delay)
	defer timer.Stop()
	for len(batch) < w.options.BatchSize {
		select {
		case b, ok := <-w.queue:
			if !ok {
				return batch
			}
			batch = append(batch, b)
		case <-timer.C:
			return batch
		}
	}
	return batch
}
