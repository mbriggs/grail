package mcp

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

// pending is one call of a write.
type pending[C Caller, T, A any] struct {
	w      Write[C, T, A]
	s      *Server[C]
	on     target[C, T]
	who    C
	in     sent
	key    string
	args   A
	expect expected
	// ask is the arguments without the token or the request ID, and asked its digest. A
	// token and a request ID are good for these alone.
	ask   map[string]any
	asked string
}

// ref names the record, or is empty if the write is on none.
func (p *pending[C, T, A]) ref(row T) string {
	if p.on.kind == "" {
		return ""
	}
	return p.on.ref(row)
}

func (p *pending[C, T, A]) request(kind, id string) request {
	return request{p.who.Actor(), kind, strings.ToLower(id), p.w.Tool, p.asked}
}

func (p *pending[C, T, A]) call(ctx context.Context) (any, error) {
	switch {
	case p.w.Safety == Destructive:
		return p.confirmed(ctx)
	case p.w.Prepare != nil:
		return p.prepared(ctx)
	case p.w.NoTransaction != nil:
		return p.alone(ctx)
	}
	return p.transaction(ctx)
}

func (p *pending[C, T, A]) requestID() string {
	id, _ := p.in.args["request_id"].(string)
	return id
}

func (p *pending[C, T, A]) load(ctx context.Context, db record.DB) (T, error) {
	var row T
	if p.on.kind == "" {
		return row, nil
	}
	row, err := p.on.load(ctx, db, p.who, p.key)
	if e, ok := errors.AsType[*Error](err); ok && e.Pointer == "/ref" {
		e.Pointer = "/" + p.on.kind
	}
	return row, err
}

// pin makes the record's own key find it from here on, since the one that was sent may
// come to name another record.
func (p *pending[C, T, A]) pin(row T) {
	if p.on.kind != "" {
		p.key = strings.TrimPrefix(p.on.ref(row), p.on.kind+":")
	}
}

// hold locks the record, if the write does, and reads it as it is then.
func (p *pending[C, T, A]) hold(ctx context.Context, tx record.Tx) (T, error) {
	row, err := p.load(ctx, tx)
	if err != nil {
		return row, err
	}
	p.pin(row)
	if p.w.Lock == nil {
		return row, nil
	}
	if err := p.w.Lock(ctx, tx, p.who, row); err != nil {
		return row, err
	}
	return p.load(ctx, tx)
}

// check refuses a record that moved on, or that is in no state for this.
func (p *pending[C, T, A]) check(ctx context.Context, db record.DB, row T) error {
	if p.w.Attempt != nil {
		if now := p.w.Attempt(row); now != p.expect.Attempt {
			return &Error{Code: Stale, Message: "its attempt has moved on; read it again before you retry", Details: map[string]any{"current": expected{now}}}
		}
	}
	why, err := p.w.blocked(ctx, db, p.who, row)
	if err != nil || why == "" {
		return err
	}
	refused := &Error{Code: GuardFailed, Message: why}
	if p.on.kind != "" {
		refused.Fix = []Call{{"get", map[string]any{"ref": p.on.ref(row)}}}
	}
	return refused
}

// transaction is an ordinary write.
func (p *pending[C, T, A]) transaction(ctx context.Context) (any, error) {
	var done written
	var earlier map[string]any
	err := p.s.settings.DB.Transaction(ctx, func(tx record.Tx) (err error) {
		var c claim
		if p.w.Safety == Once {
			// The claim commits with its result, so nobody sees it without one.
			var saved string
			if c, saved, err = p.request("once", p.requestID()).take(ctx, tx, p.s.settings.Now(), 0); err != nil {
				return err
			}
			if saved != "" {
				earlier, err = p.replay(ctx, tx, saved)
				return err
			}
		}
		if done, err = p.finish(ctx, tx); err != nil || c.id == 0 {
			return err
		}
		return c.save(ctx, tx, done.answer)
	})
	if err != nil || earlier != nil {
		return earlier, err
	}
	p.log(ctx, done)
	return done.answer, nil
}

func (p *pending[C, T, A]) finish(ctx context.Context, tx record.Tx) (written, error) {
	row, err := p.hold(ctx, tx)
	if err != nil {
		return written{}, err
	}
	return p.run(ctx, tx, row, func() (map[string]any, error) { return p.w.Run(ctx, tx, p.who, row, p.args) })
}

func (p *pending[C, T, A]) alone(ctx context.Context) (any, error) {
	db := p.s.settings.DB
	row, err := p.load(ctx, db)
	if err != nil {
		return nil, err
	}
	p.pin(row)
	done, err := p.run(ctx, db, row, func() (map[string]any, error) { return p.w.NoTransaction(ctx, db, p.who, row, p.args) })
	if err != nil {
		return nil, err
	}
	p.log(ctx, done)
	return done.answer, nil
}

// replay is the answer that this request got before. The caller may have lost access to
// the record since, and then learns only that it was done.
func (p *pending[C, T, A]) replay(ctx context.Context, db record.DB, saved string) (map[string]any, error) {
	answer := map[string]any{}
	if err := json.Unmarshal([]byte(saved), &answer); err != nil {
		return nil, err
	}
	if p.on.kind != "" {
		row, err := p.load(ctx, db)
		if gone(err) {
			answer = map[string]any{"outcome": "done"}
		} else if err != nil {
			return nil, err
		} else if p.on.ref(row) != answer["ref"] {
			answer = map[string]any{"outcome": "done"}
		}
	}
	answer["replayed"] = true
	return answer, nil
}

// cleanupTime is for what follows a failure. The client may have left by then.
const cleanupTime = 10 * time.Second

// prepared claims the request, does the slow work, and makes the change if the claim
// still holds.
func (p *pending[C, T, A]) prepared(ctx context.Context) (any, error) {
	db := p.s.settings.DB
	c, saved, err := p.request("once", p.requestID()).take(ctx, db, p.s.settings.Now(), p.w.ClaimFor)
	if err != nil {
		return nil, err
	}
	if saved != "" {
		return p.replay(ctx, db, saved)
	}
	var rest Prepared
	var done written
	ran, unclear := false, false
	defer func() {
		if !ran && !unclear {
			p.giveUp(ctx, c, rest)
		}
	}()
	if rest, err = p.slow(ctx); err != nil {
		return nil, err
	}
	err = db.Transaction(ctx, func(tx record.Tx) (err error) {
		unclear = false
		if err = c.keep(ctx, tx); err != nil {
			return err
		}
		p.w.Run = func(ctx context.Context, tx record.Tx, _ C, _ T, _ A) (map[string]any, error) {
			return rest.Run(ctx, tx)
		}
		if done, err = p.finish(ctx, tx); err != nil {
			return err
		}
		err = c.save(ctx, tx, done.answer)
		unclear = err == nil // From here only the commit can fail, and it may have worked.
		return err
	})
	if err != nil {
		return nil, err
	}
	ran = true
	p.log(ctx, done)
	return done.answer, nil
}

// slow does the work before the transaction. It stops while the claim still holds.
func (p *pending[C, T, A]) slow(ctx context.Context) (Prepared, error) {
	ctx, cancel := context.WithTimeout(ctx, p.w.ClaimFor*9/10)
	defer cancel()
	db := p.s.settings.DB
	row, err := p.load(ctx, db)
	if err != nil {
		return Prepared{}, err
	}
	p.pin(row)
	if err = p.check(ctx, db, row); err != nil {
		return Prepared{}, err
	}
	rest, err := p.w.Prepare(ctx, db, p.who, row, p.args, strings.ToLower(p.requestID()))
	if err == nil && rest.Run == nil {
		err = errors.New("mcp: Prepare of " + p.w.Tool + " returned no Run")
	}
	return rest, err
}

func (p *pending[C, T, A]) giveUp(ctx context.Context, c claim, rest Prepared) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTime)
	defer cancel()
	if rest.Undo != nil {
		if err := rest.Undo(ctx); err != nil {
			report.Send(ctx, err, report.Options{Source: "mcp"})
		}
	}
	if err := c.free(ctx, p.s.settings.DB); err != nil {
		report.Send(ctx, err, report.Options{Source: "mcp"})
	}
}

// written is a finished write, and what to log of it.
type written struct {
	answer        map[string]any
	before, after *snapshot
}

// run makes the change, and compares the record after it with before.
func (p *pending[C, T, A]) run(ctx context.Context, db record.DB, row T, change func() (map[string]any, error)) (written, error) {
	var done written
	if err := p.check(ctx, db, row); err != nil {
		return done, err
	}
	if p.on.kind != "" {
		before, err := p.on.fields(ctx, db, p.who, row)
		if err != nil {
			return done, err
		}
		done.before = &before
	}
	answer, err := change()
	if err != nil {
		return done, err
	}
	done.answer = map[string]any{"outcome": "changed"}
	if p.on.kind != "" {
		done.answer["ref"] = p.on.ref(row)
		err := p.readBack(ctx, db, &done)
		if err != nil && p.w.NoTransaction == nil {
			return written{}, err
		}
		if err != nil {
			// The change is saved already, so the answer can't be an error.
			report.Send(ctx, err, report.Options{Source: "mcp"})
			done.answer["note"] = "it is done, but the record couldn't be read afterwards; get it to see how it is now"
		}
	}
	maps.Copy(done.answer, answer)
	return done, nil
}

// readBack reads the record as the change left it. One that is gone was removed by it.
func (p *pending[C, T, A]) readBack(ctx context.Context, db record.DB, d *written) error {
	row, err := p.on.load(ctx, db, p.who, p.key)
	if gone(err) {
		return nil
	}
	if err != nil {
		return err
	}
	after, err := p.on.fields(ctx, db, p.who, row)
	if err != nil {
		return err
	}
	d.after = &after
	was, err := p.s.digest(d.before)
	if err != nil {
		return err
	}
	is, err := p.s.digest(d.after)
	if err != nil {
		return err
	}
	if was == is {
		d.answer["outcome"] = "unchanged"
	}
	if after.State != "" {
		d.answer["state"] = after.State
	}
	return nil
}

// log says what changed, once it is saved. Values can be personal details, so a resource
// has to ask for those.
func (p *pending[C, T, A]) log(ctx context.Context, d written) {
	list := []any{"actor", p.who.Actor(), "tool", p.w.Tool, "outcome", d.answer["outcome"]}
	if id := p.requestID(); id != "" {
		list = append(list, "request_id", id)
	}
	if d.before != nil {
		list = append(list, "ref", d.answer["ref"], "state_before", d.before.State)
		var after snapshot
		if d.after != nil {
			after = *d.after
		}
		list = append(list, "state_after", after.State, "changed", differing(d.before.Fields, after.Fields))
		if p.on.logged {
			list = append(list, "before", d.before.Fields, "after", after.Fields)
		}
	}
	slog.InfoContext(ctx, "grail.mcp.write", list...)
}

// differing are the names of the fields whose values aren't the same.
func differing(before, after any) []string {
	was, _ := object(before) //nolint:errcheck // Both were written as JSON already.
	is, _ := object(after)   //nolint:errcheck // The same.
	all := maps.Clone(was)
	if all == nil {
		all = map[string]any{}
	}
	maps.Copy(all, is)
	names := []string{}
	for _, name := range sortedKeys(all) {
		a, _ := encode(was[name]) //nolint:errcheck // It came from JSON.
		b, _ := encode(is[name])  //nolint:errcheck // It came from JSON.
		if string(a) != string(b) {
			names = append(names, name)
		}
	}
	return names
}
