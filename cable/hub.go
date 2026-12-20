// Package cable provides coalesced invalidations and ordered, retained
// message streams backed by PostgreSQL or SQLite.
package cable

import (
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"
)

// Hub fans out refresh signals. Use one hub per database. PostgreSQL
// receives signals from LISTEN. SQLite writers can signal local readers
// after commit. The zero value is ready for use.
type Hub struct {
	Logger       *slog.Logger
	ready        chan struct{}
	topics       map[string]map[hubTarget]struct{}
	IdleInterval time.Duration
	mu           sync.Mutex
}

// Each target is either a direct subscriber or an existing shared poll.
type hubTarget struct {
	ch   chan struct{}
	poll *poll
}

// Subscribe returns a buffered signal and a function to stop receiving it.
func (h *Hub) Subscribe(topics ...string) (<-chan struct{}, func()) {
	topics = slices.Clone(topics)
	target := hubTarget{ch: make(chan struct{}, 1)}
	h.add(target, topics...)
	return target.ch, func() { h.remove(target, topics...) }
}

func (h *Hub) add(target hubTarget, topics ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.topics == nil {
		h.topics = make(map[string]map[hubTarget]struct{})
	}
	for _, topic := range topics {
		if h.topics[topic] == nil {
			h.topics[topic] = make(map[hubTarget]struct{})
		}
		h.topics[topic][target] = struct{}{}
	}
}

func (h *Hub) remove(target hubTarget, topics ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, topic := range topics {
		delete(h.topics[topic], target)
		if len(h.topics[topic]) == 0 {
			delete(h.topics, topic)
		}
	}
}

// An empty topic refreshes every subscription after a listener reconnect.
func (h *Hub) signal(topic string) {
	pending := make([]*poll, 0, 8)
	wake := func(subs map[hubTarget]struct{}) {
		for target := range subs {
			if target.poll != nil {
				pending = append(pending, target.poll)
				continue
			}
			select {
			case target.ch <- struct{}{}:
			default:
			}
		}
	}
	h.mu.Lock()
	if topic != "" {
		wake(h.topics[topic])
	} else {
		// A waiting receiver can consume a refresh between two sends.
		// Visit each subscription once even when it spans several topics.
		all := make(map[hubTarget]struct{})
		for _, subs := range h.topics {
			maps.Copy(all, subs)
		}
		wake(all)
	}
	h.mu.Unlock()

	// Registration holds Listener.mu before Hub.mu. Release Hub.mu
	// before taking any listener lock, then check the poll is still live.
	for _, p := range pending {
		p.listener.notify(p)
	}
}

// Ready closes once, after PostgreSQL acknowledges the first LISTEN.
// It is a startup barrier. Subscriptions receive a refresh on every reconnect.
func (h *Hub) Ready() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ready == nil {
		h.ready = make(chan struct{})
	}
	return h.ready
}

func (h *Hub) connected() {
	h.signal("")
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ready == nil {
		h.ready = make(chan struct{})
	}
	select {
	case <-h.ready:
	default:
		close(h.ready)
	}
}
