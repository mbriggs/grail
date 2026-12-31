package mcp

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

const (
	maxRefs = 50
	// maxWait answers before a load balancer gives up on a quiet request.
	maxWait      = 50 * time.Second
	interval     = 2 * time.Second
	waitsByActor = 4
	waitsInAll   = 100
)

// waits counts those under way in this process, since each asks the database again and
// again.
type waits struct {
	mu     sync.Mutex
	all    int
	actors map[string]int
}

func (w *waits) enter(actor string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.all == waitsInAll || w.actors[actor] == waitsByActor {
		return false
	}
	w.all++
	w.actors[actor]++
	return true
}

func (w *waits) leave(actor string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.all--
	if w.actors[actor]--; w.actors[actor] == 0 {
		delete(w.actors, actor)
	}
}

func (s *Server[C]) waitTool(visible []resource[C]) *tool[C] {
	states := eachKind(visible, func(res resource[C]) []string { return res.about().Until })
	return &tool[C]{Name: "wait", Reads: true, Idempotent: true,
		Description: "Wait for work to finish: polls every 2s until every ref is in one of the until states. Stops early with failed when a ref lands in a failure state, " +
			"and with no_worker when no worker would move the work along. timeout_s defaults to 50. until takes the states get reports, per resource: " + states + ".",
		Input: inputs(map[string]*schema{
			"refs":      {Type: "array", Items: &schema{Type: "string"}, MinItems: new(1), MaxItems: new(maxRefs)},
			"until":     {Type: "array", Items: &schema{Type: "string"}, MinItems: new(1), MaxItems: new(maxList)},
			"timeout_s": {Type: "integer", Minimum: new(1), Maximum: new(int(maxWait.Seconds()))},
		}, "refs", "until"),
		run: func(ctx context.Context, who C, in sent) (any, error) {
			q, err := into[waiting](in.args)
			if err != nil {
				return nil, err
			}
			if !s.waits.enter(who.Actor()) {
				return nil, &Error{Code: Busy, Message: "too many waits are under way; let one finish first"}
			}
			defer s.waits.leave(who.Actor())
			return s.wait(ctx, who, q)
		}}
}

type waiting struct {
	Refs    []string `json:"refs"`
	Until   []string `json:"until"`
	Timeout int      `json:"timeout_s"`
}

type waited struct {
	Reached  bool                      `json:"reached"`
	States   map[string]string         `json:"states"`
	Facts    map[string]map[string]any `json:"facts"`
	Failed   []string                  `json:"failed,omitempty"`
	TimedOut bool                      `json:"timed_out,omitzero"`
}

type awaited[C Caller] struct {
	res resource[C]
	key string
}

var errStopping = errors.New("mcp: the web server is stopping")

// wait holds nothing of the database's while it sleeps. Its time covers the queries too.
func (s *Server[C]) wait(ctx context.Context, who C, q waiting) (any, error) {
	limit := maxWait
	if q.Timeout > 0 {
		limit = time.Duration(q.Timeout) * time.Second
	}
	// Answer before the call's own time is up.
	limit = min(limit, s.settings.CallTime*9/10)
	looking, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	looking, interrupt := context.WithCancelCause(looking)
	defer context.AfterFunc(s.stopping, func() { interrupt(errStopping) })() //nolint:contextcheck // The server stops, not the request.
	// Another failure at the same moment is still a failure.
	late := func(err error) bool {
		return ctx.Err() == nil && looking.Err() != nil && report.IsOnly(err, looking.Err())
	}
	// Otherwise a wait outlasts the server's shutdown, which would then cut it off.
	web.OnShutdown(ctx, s, func(context.Context) error { s.stop(); return nil }) //nolint:contextcheck // The hook outlives its request.
	all, err := s.awaited(looking, who, q)
	var last *waited
	poll := time.NewTicker(interval)
	defer poll.Stop()
	for err == nil {
		var now waited
		if now, err = s.look(looking, who, all, q.Until); err != nil {
			break
		}
		if now.Reached || len(now.Failed) > 0 {
			return now, nil
		}
		last = &now
		if err = s.moving(looking); err != nil {
			break
		}
		select {
		case <-looking.Done():
			err = looking.Err()
		case <-poll.C:
			err = looking.Err()
		}
	}
	if !late(err) {
		return nil, err
	}
	if last == nil {
		return nil, &Error{Code: Timeout, Message: "the first look took too long; wait for fewer refs, or try again"}
	}
	last.TimedOut = true
	return *last, nil
}

func (s *Server[C]) moving(ctx context.Context) error {
	if s.settings.WorkerRunning == nil {
		return nil
	}
	running, err := s.settings.WorkerRunning(ctx, s.settings.DB)
	if err == nil && !running {
		return &Error{Code: NoWorker, Message: "no worker is running, so these won't change"}
	}
	return err
}

func (s *Server[C]) awaited(ctx context.Context, who C, q waiting) ([]awaited[C], error) {
	var all []awaited[C]
	for i, text := range q.Refs {
		at := "/refs/" + strconv.Itoa(i)
		res, key, err := s.resolve(ctx, who, text, at)
		if err != nil {
			return nil, err
		}
		until := res.about().Until
		if len(until) == 0 {
			return nil, &Error{Code: InvalidParams, Message: "nothing about " + res.about().Kind + " can be waited for", Pointer: at}
		}
		if !slices.ContainsFunc(q.Until, func(state string) bool { return slices.Contains(until, state) }) {
			return nil, &Error{Code: InvalidParams, Message: "until has no state that " + text + " can reach; " + res.about().Kind + " waits for " + strings.Join(until, ", "), Pointer: "/until"}
		}
		all = append(all, awaited[C]{res, key})
	}
	return all, nil
}

func (s *Server[C]) look(ctx context.Context, who C, all []awaited[C], until []string) (waited, error) {
	now := waited{Reached: true, States: map[string]string{}, Facts: map[string]map[string]any{}}
	for _, one := range all {
		found, err := one.res.locate(ctx, s.settings.DB, who, one.key)
		if err != nil {
			return now, err
		}
		now.States[found.ref], now.Facts[found.ref] = found.state, fit(found.facts)
		if slices.Contains(until, found.state) {
			continue
		}
		now.Reached = false
		if slices.Contains(one.res.about().Failed, found.state) {
			now.Failed = append(now.Failed, found.ref)
		}
	}
	return now, nil
}
