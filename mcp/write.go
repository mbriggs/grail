package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/record"
)

// Safety is what happens when a call is sent twice.
type Safety string

const (
	// Repeatable changes nothing the second time.
	Repeatable Safety = "repeatable"
	// Expects takes the attempt that the agent read, and refuses if it has moved on.
	Expects Safety = "expects"
	// Once takes an ID that the agent chose. Sending it again within two days returns the
	// first answer.
	Once Safety = "once"
	// Destructive shows a preview first, and goes on once the person agrees. With
	// Settings.AllowAgentConfirm, an agent can agree in their place.
	Destructive Safety = "destructive"
)

// Write is a tool that changes a T, or with None, no one record. A holds its arguments,
// except the ref of the record, which Write adds under its kind. The
// names request_id, confirm and expect are taken.
//
// It has one of Run, NoTransaction and Prepare, or a Preview that returns a Run. Run is one transaction, so a write that
// fails changes nothing.
type Write[C Caller, T, A any] struct {
	Tool, Description string
	Safety            Safety
	// Scope is what a caller needs, besides the one to read the record.
	Scope string
	// Refuse says why a caller can't use it whatever they allowed, as when it's for
	// administrators, or nothing if they can. Their list of tools leaves it out.
	Refuse func(C) string
	// Outside says that it reaches another system.
	Outside bool
	// Blocked says why it can't be used on a record now, or nothing if it can.
	Blocked func(T) string
	// Refused is Blocked for what only the database knows. It is asked when an agent reads
	// the record, and again before the change, once Lock holds the record.
	Refused func(ctx context.Context, db record.DB, who C, row T) (string, error)
	// Args are arguments that get fills in for a record.
	Args func(T) map[string]any
	// Asks are arguments that a record needs although the schema calls them optional.
	Asks func(T) []string
	// Attempt is the attempt that Expects compares.
	Attempt func(T) int64
	// Lock holds the record until the write is done. Expects and Destructive need it, so
	// that what they checked is still true.
	Lock func(ctx context.Context, tx record.Tx, who C, row T) error
	// Preview is what Destructive would do. If it searches for what to change, return that
	// as Targets with a Run, or something that nobody saw could be changed.
	Preview func(ctx context.Context, db record.DB, who C, row T, args A) (Preview, error)
	// Run makes the change. Its answer can have more fields, and an outcome if comparing
	// the record's fields wouldn't tell.
	Run func(ctx context.Context, tx record.Tx, who C, row T, args A) (map[string]any, error)
	// NoTransaction is for a Repeatable write that waits for another system, or changes many
	// records in turn. What it did before it failed stays.
	NoTransaction func(ctx context.Context, db record.DB, who C, row T, args A) (map[string]any, error)
	// Prepare is for a Once write with slow work to do first, as on a file. Only what it
	// returns runs in a transaction, and is certain to happen once. The slow work happens
	// again if the process dies, so make it safe to repeat. It can pass the request ID to
	// a system that takes one.
	Prepare func(ctx context.Context, db record.DB, who C, row T, args A, request string) (Prepared, error)
	// ClaimFor is how long Prepare can take before the same call may start again. Zero
	// means ten minutes.
	ClaimFor time.Duration
}

// Prepared is what is left of a write after its slow work.
type Prepared struct {
	Run func(ctx context.Context, tx record.Tx) (map[string]any, error)
	// Undo removes what the slow work left behind when the write fails. It can be nil if
	// that does no harm.
	Undo func(context.Context) error
}

// None is for a write that is on no one record.
type None struct{}

// Preview is what can't be undone, for whoever has to agree.
type Preview struct {
	Summary      string         `json:"summary"`
	Counts       map[string]any `json:"counts,omitempty"`
	Irreversible []string       `json:"irreversible"`
	// Targets are what the write acts on, such as the sorted IDs that a filter found. They
	// are compared as JSON, so a struct needs exported fields. The agent doesn't see them. If they differ once the person has agreed, it starts over.
	Targets any `json:"-"`
	// Run makes the change in place of the write's own Run, on just what this preview found.
	// It needs Targets.
	// The one that runs comes from a preview made in the same transaction.
	Run func(ctx context.Context, tx record.Tx) (map[string]any, error) `json:"-"`
}

// Action is a Write on a T, with arguments of any type.
type Action[C Caller, T any] interface {
	bind(s *Server[C], on target[C, T]) (offerer[C, T], error)
}

// Offer suggests a write that is on no one record.
type Offer[T any] struct {
	Tool string
	// Blocked says why it can't be used on a record now, or nothing if it can.
	Blocked func(T) string
	Args    func(T) map[string]any
}

// declared is a tool of the application's, for any caller.
type declared[C Caller] struct {
	tool[C]
	scope, reads string // Reads is the scope of its record, if it has one.
	refuse       func(C) string
}

// lacks are the scopes that a caller is missing.
func (c *declared[C]) lacks(who C) []string {
	var list []string
	for _, scope := range []string{c.reads, c.scope} {
		if scope != "" && !who.Allows(scope) && !slices.Contains(list, scope) {
			list = append(list, scope)
		}
	}
	return list
}

func needs(name string, scopes []string) string {
	return name + " needs a scope that the user hasn't allowed: " + strings.Join(scopes, ", ")
}

// refusal says why a caller can't use it, or nothing if they can.
func (c *declared[C]) refusal(who C) string {
	if c.refuse != nil {
		if why := c.refuse(who); why != "" {
			return why // No scope would help.
		}
	}
	if scopes := c.lacks(who); len(scopes) > 0 {
		return needs(c.Name, scopes)
	}
	return ""
}

// target is how a write finds its record.
type target[C Caller, T any] struct {
	kind, scope string
	logged      bool
	load        func(ctx context.Context, db record.DB, who C, key string) (T, error)
	ref         func(T) string
	// fields are the state and the fields, to compare before with after.
	fields func(ctx context.Context, db record.DB, who C, row T) (snapshot, error)
}

type snapshot struct {
	State  string `json:"state,omitempty"`
	Fields any    `json:"fields"`
}

type expected struct {
	Attempt int64 `json:"attempt_id"`
}

const uuidPattern = "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$"

// addTo makes a write that is on no one record a Part of a Server.
func (w Write[C, T, A]) addTo(s *Server[C]) error {
	if reflect.TypeFor[T]() != reflect.TypeFor[None]() {
		return fmt.Errorf("write %q belongs in the Writes of its resource", w.Tool)
	}
	_, err := w.bind(s, target[C, T]{})
	return err
}

func (w Write[C, T, A]) mistake(on target[C, T]) string {
	ways := 0
	for _, has := range []bool{w.Run != nil, w.NoTransaction != nil, w.Prepare != nil} {
		if has {
			ways++
		}
	}
	checked := w.Safety == Expects || w.Safety == Destructive
	for _, rule := range []struct {
		broken bool
		why    string
	}{
		{w.Tool == "" || w.Description == "" || w.Scope == "", "needs a Tool, a Description and a Scope"},
		{!slices.Contains([]Safety{Repeatable, Expects, Once, Destructive}, w.Safety), "needs a Safety"},
		{ways > 1 || ways == 0 && w.Safety != Destructive, "needs one of Run, NoTransaction and Prepare"},
		{w.NoTransaction != nil && (w.Safety != Repeatable || w.Lock != nil), "can use NoTransaction only if it is Repeatable, without Lock"},
		{(w.Prepare != nil) && w.Safety != Once, "can use Prepare only if it is Once"},
		{(w.Preview != nil) != (w.Safety == Destructive), "needs a Preview exactly if it is Destructive"},
		{(w.Attempt != nil) != (w.Safety == Expects), "needs an Attempt exactly if it Expects one"},
		{checked && on.kind != "" && w.Lock == nil, "needs a Lock"},
	} {
		if rule.broken {
			return rule.why
		}
	}
	return ""
}

// bind makes the tool.
func (w Write[C, T, A]) bind(s *Server[C], on target[C, T]) (offerer[C, T], error) {
	if why := w.mistake(on); why != "" {
		return nil, fmt.Errorf("write %q %s", w.Tool, why)
	}
	input, err := w.input(on, s.settings.AllowAgentConfirm)
	if err != nil {
		return nil, fmt.Errorf("write %q: %w", w.Tool, err)
	}
	w.ClaimFor = cmp.Or(w.ClaimFor, 10*time.Minute)
	c := &declared[C]{scope: w.Scope, reads: on.scope, refuse: w.Refuse, tool: tool[C]{Name: w.Tool, Description: w.Description, Input: input,
		Destructive: w.Safety == Destructive, Idempotent: w.Safety == Repeatable, Outside: w.Outside}}
	if w.Prepare != nil {
		c.Time = w.ClaimFor
	}
	c.run = func(ctx context.Context, who C, in sent) (any, error) {
		p, err := w.read(s, on, who, in)
		if err != nil {
			return nil, err
		}
		return p.call(ctx)
	}
	if err := s.declare(c); err != nil {
		return nil, err
	}
	return func(ctx context.Context, db record.DB, who C, row T) (offer, error) {
		return w.offer(ctx, db, c, on, who, row)
	}, nil
}

func (w Write[C, T, A]) input(on target[C, T], agentConfirms bool) (*schema, error) {
	input, err := schemaFor[A]()
	if err != nil {
		return nil, err
	}
	if input.Type != "object" || input.Closed == nil {
		return nil, errors.New("its arguments must be a struct")
	}
	// These mean one thing in every tool, whether or not this one takes them.
	for _, name := range []string{"request_id", "confirm", "expect", on.kind} {
		if input.Properties[name] != nil {
			return nil, fmt.Errorf("its argument %q has a name that mcp adds", name)
		}
	}
	add := func(name string, s *schema, required bool) {
		input.Properties[name] = s
		if required {
			input.Required = append(input.Required, name)
		}
	}
	if on.kind != "" {
		add(on.kind, &schema{Type: "string", Description: "its ref, as " + Ref(on.kind, "…")}, true)
	}
	switch w.Safety {
	case Repeatable:
	case Expects:
		expect, err := schemaFor[expected]()
		if err != nil {
			return nil, err
		}
		expect.Description = "the attempt that get showed"
		add("expect", expect, true)
	case Once:
		add("request_id", &schema{Type: "string", Pattern: uuidPattern, Description: "a UUID you choose; send it again to retry"}, true)
	case Destructive:
		if !agentConfirms {
			break
		}
		add("confirm", &schema{Type: "string", Description: "the token that the preview returned; leave it out to preview"}, false)
	}
	return input, nil
}

// offer is a write that get suggests, or says is blocked.
type offer struct {
	Call
	// Needs are arguments that only the agent can fill in.
	Needs   []string `json:"needs,omitempty"`
	Ready   bool     `json:"ready"`
	Blocked string   `json:"blocked_reason,omitempty"`
}

type offerer[C Caller, T any] func(ctx context.Context, db record.DB, who C, row T) (offer, error)

// ready fills in an offer that isn't blocked.
func (o *offer) ready(input *schema) {
	if o.Ready = o.Blocked == ""; o.Ready && input.Properties["request_id"] != nil {
		o.Args["request_id"] = newID()
	}
}

func (w Write[C, T, A]) offer(ctx context.Context, db record.DB, c *declared[C], on target[C, T], who C, row T) (offer, error) {
	o := offer{Call: Call{w.Tool, map[string]any{on.kind: on.ref(row)}}, Blocked: c.refusal(who)}
	if w.Args != nil && o.Blocked == "" {
		maps.Copy(o.Args, w.Args(row))
	}
	if o.Blocked == "" {
		var err error
		if o.Blocked, err = w.blocked(ctx, db, who, row); err != nil {
			return o, err
		}
	}
	o.ready(c.Input)
	needed := c.Input.Required
	if w.Asks != nil {
		needed = slices.Concat(needed, w.Asks(row))
	}
	o.need(needed)
	return o, nil
}

// need names the arguments that aren't filled in.
func (o *offer) need(names []string) {
	for _, name := range names {
		if _, ok := o.Args[name]; !ok {
			o.Needs = append(o.Needs, name)
		}
	}
}

func (w Write[C, T, A]) blocked(ctx context.Context, db record.DB, who C, row T) (string, error) {
	if w.Blocked != nil {
		if why := w.Blocked(row); why != "" {
			return why, nil
		}
	}
	if w.Refused == nil {
		return "", nil
	}
	return w.Refused(ctx, db, who, row)
}

// on is the offer for a record of a write that is on none.
func (o Offer[T]) on(refusal string, input *schema, row T) offer {
	made := offer{Call: Call{o.Tool, map[string]any{}}, Blocked: refusal}
	if o.Args != nil && refusal == "" {
		maps.Copy(made.Args, o.Args(row))
	}
	if made.Blocked == "" && o.Blocked != nil {
		made.Blocked = o.Blocked(row)
	}
	made.ready(input)
	made.need(input.Required)
	return made
}

// read takes a call apart.
func (w Write[C, T, A]) read(s *Server[C], on target[C, T], who C, in sent) (*pending[C, T, A], error) {
	p := &pending[C, T, A]{w: w, s: s, on: on, who: who, in: in, ask: maps.Clone(in.args)}
	delete(p.ask, "confirm")
	delete(p.ask, "request_id")
	own := maps.Clone(p.ask)
	if on.kind != "" {
		text, _ := own[on.kind].(string)
		delete(own, on.kind)
		kind, key, ok := strings.Cut(strings.TrimSpace(text), ":")
		if !ok {
			kind, key = on.kind, kind
		}
		if kind != on.kind {
			return nil, &Error{Code: InvalidParams, Message: "send the ref of a " + on.kind + ", not a " + kind, Pointer: "/" + on.kind}
		}
		if p.key = strings.TrimSpace(key); p.key == "" {
			return nil, &Error{Code: InvalidParams, Message: "the ref has no key", Pointer: "/" + on.kind}
		}
	}
	var err error
	if expect, ok := own["expect"].(map[string]any); ok {
		delete(own, "expect")
		if p.expect, err = into[expected](expect); err != nil {
			return nil, err
		}
	}
	if p.args, err = into[A](own); err != nil {
		return nil, err
	}
	p.asked, err = s.digest(p.ask)
	return p, err
}
