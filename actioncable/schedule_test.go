package actioncable

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sim"
)

type streamOp struct {
	id, slot, command string
}

type streamProbe struct {
	pending          *event
	generation, next int
	revoked, stopped bool
}

// Each producer always has a value waiting. An outstanding handoff can be
// acknowledged, replaced, revoked or canceled by disconnecting the actor.
func (p *streamProbe) run(ctx context.Context, send Transmit) error {
	defer func() { p.stopped = true }()
	for n := 1; ; n++ {
		if err := send(context.WithoutCancel(ctx), p.generation*1000+n); err != nil {
			if p.revoked {
				return ErrUnauthorized
			}
			return err
		}
	}
}

func TestStreamSchedule(t *testing.T) {
	seeds, err := sim.Seeds()
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		replay := func(ops []streamOp) (string, error) {
			return replayStreams(t, ops)
		}
		for _, seed := range seeds {
			ops := sim.ModelSchedule(seed, 100, func(r *rand.Rand) streamOp {
				return streamOp{
					[]string{"a", "b"}[r.IntN(2)],
					[]string{"", "room", "news"}[r.IntN(3)],
					[]string{"start", "start", "ack", "ack", "stop", "pause", "revoke", "reconnect"}[r.IntN(8)],
				}
			})
			if failure := sim.Check(seed, ops, replay); failure != nil {
				t.Fatal(failure)
			}
		}
	})
}

func replayStreams(t *testing.T, ops []streamOp) (string, error) {
	ctx := t.Context()
	c := session{ctx: ctx, subs: map[string]*subscription{}, events: make(chan event)}
	// A stale event must be discarded before it can attempt a socket write.
	blocked, cancel := context.WithCancel(ctx)
	cancel()
	guard := session{ctx: blocked, subs: c.subs}
	connect := func(id string) {
		child, stop := context.WithCancel(ctx)
		c.subs[id] = &subscription{id: id, ctx: child, cancel: stop}
	}
	connect("a")
	connect("b")
	defer func() {
		for _, sub := range c.subs {
			if err := c.remove(sub); err != nil {
				t.Errorf("disconnect %s: %v", sub.id, err)
			}
		}
	}()
	type slot struct{ id, name string }
	live := map[slot]*streamProbe{}
	for step, op := range ops {
		key := slot{op.id, op.slot}
		sub := c.subs[op.id]
		p := live[key]
		var retired []*streamProbe
		var got, want error
		switch op.command {
		case "ack":
			if p != nil {
				p.pending.written <- nil
				p.pending = nil
				p.next++
			}
		case "start", "stop", "revoke":
			change := StreamChange{Name: op.slot}
			if p != nil {
				if op.command == "revoke" {
					p.revoked = true
					want = ErrUnauthorized
				}
				retired = append(retired, p)
				delete(live, key)
			}
			if op.command == "start" {
				producer := &streamProbe{generation: step + 1, next: 1}
				change.Stream = producer.run
				live[key] = producer
			}
			got = c.respond(sub, change)
		case "pause", "reconnect":
			for k, source := range live {
				if k.id == op.id {
					retired = append(retired, source)
					delete(live, k)
				}
			}
			if op.command == "pause" {
				got = c.respond(sub, StopAllStreams{})
			} else {
				got = c.remove(sub)
				connect(op.id)
			}
		}
		if !errtree.Exact(got, want) {
			return "revocation", fmt.Errorf("step %d %+v: got %s want %s", step, op, fmt.Sprint(got), fmt.Sprint(want))
		}
		synctest.Wait()
		for _, old := range retired {
			if !old.stopped || old.pending.source.Err() == nil {
				return "stop", fmt.Errorf("step %d: generation %d still active", step, old.generation)
			}
			if err := guard.deliver(*old.pending); err != nil {
				return "late write", fmt.Errorf("step %d: retired generation %d reached writer: %w", step, old.generation, err)
			}
		}
		// Exactly one operation can create demand. Leave all other handoffs
		// pending to exercise cancellation while the writer is busy.
		for k, active := range live {
			if active.pending == nil {
				select {
				case e := <-c.events:
					active.pending = &e
				default:
					return "missing", fmt.Errorf("step %d: no value for %+v", step, k)
				}
			}
			e := active.pending
			if active.stopped || e.sub != c.subs[k.id] || e.err != nil || e.source.Err() != nil || string(e.data) != strconv.Itoa(active.generation*1000+active.next) {
				return "order", fmt.Errorf("step %d slot %+v: got %s (%s), want generation %d sequence %d", step, k, e.data, fmt.Sprint(e.err), active.generation, active.next)
			}
		}
		select {
		case e := <-c.events:
			return "duplicate", fmt.Errorf("step %d: unexpected value %s", step, e.data)
		default:
		}
	}
	return "", nil
}
