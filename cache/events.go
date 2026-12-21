package cache

import (
	"context"
	"log/slog"
	"time"

	"github.com/mbriggs/grail/cache/internal/counter"
	"github.com/mbriggs/grail/internal/assert"
)

type EventKind string

const (
	Read        EventKind = "read"
	ReadMulti   EventKind = "read_multi"
	Exists      EventKind = "exists"
	Write       EventKind = "write"
	WriteMulti  EventKind = "write_multi"
	Delete      EventKind = "delete"
	DeleteMulti EventKind = "delete_multi"
	Clear       EventKind = "clear"
	Increment   EventKind = "increment"
	Decrement   EventKind = "decrement"
	Prune       EventKind = "prune"
	Fetch       EventKind = "fetch"
	FetchMulti  EventKind = "fetch_multi"
	FetchHit    EventKind = "fetch_hit"
	Generate    EventKind = "generate"
	LeaseWait   EventKind = "lease_wait"
)

// Event describes one operation. It omits keys, namespaces, values and errors.
type Event struct {
	Kind      EventKind
	During    EventKind // Fetch or FetchMulti for a fetch phase.
	Duration  time.Duration
	Count     int   // Requested keys, including duplicates.
	Hits      int   // Distinct hits.
	LocalHits int   // Hits served by the request-local view.
	Affected  int64 // Successful writes or rows removed.
	Polls     int   // LeaseWait inspections, including the first.
	Failed    bool
	Stale     bool // LeaseWait returned an expired value within StaleFor.
}

// Observer runs synchronously and may be called concurrently. Keep it fast.
type Observer func(context.Context, Event)

type listener struct{ observe Observer }

// WithObserver replaces the observer for cache calls using ctx. Nil disables it.
func WithObserver(ctx context.Context, observe Observer) context.Context {
	if observe == nil {
		return context.WithValue(ctx, counter.Key{}, nil)
	}
	return context.WithValue(ctx, counter.Key{}, listener{observe})
}

func (l listener) Counter(ctx context.Context, kind string, start time.Time, changed bool, err error) {
	op := operation{Event: Event{Kind: EventKind(kind), Count: 1}, start: start, ctx: ctx, observe: l.observe}
	if op.Kind == Read {
		op.read(&changed, &err)
	} else {
		op.changed(&changed, &err)
	}
}

func LogEvents(logger *slog.Logger) Observer {
	if logger == nil {
		logger = slog.Default()
	}
	return func(ctx context.Context, e Event) {
		args := []any{"operation", string(e.Kind), "during", string(e.During),
			"count", e.Count, "hits", e.Hits, "local_hits", e.LocalHits,
			"affected", e.Affected, "duration", e.Duration, "failed", e.Failed}
		if e.Kind == LeaseWait {
			args = append(args, "polls", e.Polls, "stale", e.Stale)
		}
		logger.InfoContext(ctx, "cache", args...)
	}
}

type operation struct {
	start   time.Time
	ctx     context.Context //nolint:containedctx // The observer receives the context of the operation being reported.
	observe Observer
	// Only mixed batches need the intersection with successfully decoded keys.
	localKeys []string
	Event
}

// The outer call owns the event. Its private context suppresses nested
// calls such as a batch split across shards. Loaders get the original ctx.
func begin(ctx context.Context, kind EventKind, count int) (context.Context, *operation) {
	current, _ := ctx.Value(counter.Key{}).(listener)
	observe := current.observe
	if observe == nil {
		return ctx, nil
	}
	op := &operation{Event: Event{Kind: kind, Count: count}, start: time.Now(), ctx: ctx, observe: observe}
	return context.WithValue(ctx, counter.Key{}, op), op
}

func (op *operation) end(err error) {
	if op == nil {
		return
	}
	op.LocalHits = min(op.Hits, op.LocalHits)
	op.Duration = time.Since(op.start)
	op.Failed = op.Failed || err != nil
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			slog.ErrorContext(op.ctx, "cache observer panicked")
		}
	}()
	op.observe(op.ctx, op.Event)
}

func (op *operation) finish(err *error) {
	if op != nil && *err == nil && (op.Kind == Write || op.Kind == WriteMulti) {
		op.Affected = int64(op.Count)
	}
	op.end(*err)
}

func (op *operation) read(hit *bool, err *error) {
	if op != nil && *hit {
		op.Hits = 1
	}
	op.end(*err)
}

func (op *operation) changed(ok *bool, err *error) {
	if op != nil && *ok {
		op.Affected = 1
	}
	op.end(*err)
}

func (op *operation) removed(n *int64, err *error) {
	if op != nil {
		op.Affected = *n
	}
	op.end(*err)
}

func batchRead[T any](op *operation, rows *map[string]T, err *error) {
	if op == nil {
		return
	}
	defer op.end(*err)
	op.Hits = len(*rows)
	if op.localKeys == nil {
		return
	}
	op.LocalHits = 0
	for _, k := range op.localKeys {
		if _, ok := (*rows)[k]; ok {
			op.LocalHits++
		}
	}
}

func fetchPhase(ctx context.Context, kind, during EventKind, count int) (context.Context, *operation) {
	inner, op := begin(ctx, kind, count)
	if op != nil {
		op.During = during
	}
	return inner, op
}

func (op *operation) fetched(hit bool, err error) {
	if op == nil {
		return
	}
	if hit {
		op.Hits = 1
	}
	op.end(err)
	if !hit || err != nil {
		return
	}
	_, event := fetchPhase(op.ctx, FetchHit, Fetch, 1)
	event.Hits = 1
	event.LocalHits = op.LocalHits
	event.end(nil)
}

func generate(ctx context.Context, during EventKind, load func(context.Context) ([]byte, error)) (data []byte, err error) {
	_, op := fetchPhase(ctx, Generate, during, 1)
	if op == nil {
		return load(ctx)
	}
	returned := false
	defer func() {
		if !returned {
			op.Failed = true
		}
		op.end(err)
	}()
	data, err = load(ctx)
	returned = true
	return data, err
}
