// Package mcp lets agents work an application through the Model Context Protocol. An
// application declares each kind of record that agents can read, and a Server answers
// for all of them at one address.
package mcp

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/signed"
)

// Caller is whoever a request acts for. The application's own type usually holds an
// oauth.Access, which has Allows, and what else its queries need.
type Caller interface {
	// Actor owns cursors, confirmations and request IDs. It is never empty, and no two
	// users or programs share one.
	Actor() string
	Allows(scope string) bool
}

// Settings are what a Server needs from the application.
type Settings[C Caller] struct {
	Name, Version string
	// Instructions tell an agent how to start.
	Instructions string
	// Key signs cursors and confirmations. It has at least 32 bytes.
	Key []byte
	DB  record.DB
	// Caller says who a request acts for. Whatever stands in front of the Server has
	// checked the token already, so an error here is a failure.
	Caller func(context.Context) (C, error)
	// Forbid answers a call that lacks a scope, so that a client can ask its user for it,
	// and reports whether it did. oauth.Forbid does this. Without it, the agent reads why.
	Forbid func(w http.ResponseWriter, r *http.Request, scopes ...string) bool
	// Explain turns the application's own errors into one for the agent, or returns nil.
	// The database's errors are explained already.
	Explain func(error) *Error
	// WorkerRunning lets wait stop early when nothing would move the work along.
	WorkerRunning func(ctx context.Context, db record.DB) (bool, error)
	// AllowAgentConfirm lets an agent confirm a destructive write itself, when its client
	// can't ask the person: it gets the preview, and a token to go on with. Without it,
	// such a client can't use those writes. Text that an agent reads can mislead it, so
	// allow this only if the loss could be made good.
	AllowAgentConfirm bool
	// MaxMessage is the most bytes in a request. Zero means 1 MiB.
	MaxMessage int64
	// CallTime is how long a call can take, whatever the web server allows. Zero means a
	// minute. Set it below the time that a proxy waits for an answer.
	CallTime time.Duration
	// Now is for tests.
	Now func() time.Time
}

// Server answers agents. Put it behind a check of the caller's token, at one address
// that cookies don't open:
//
//	public.Handle("/mcp", oauthServer.Protect("/mcp", server))
type Server[C Caller] struct {
	settings  Settings[C]
	hashKey   []byte
	cursors   *signed.Verifier[cursor]
	confirms  *signed.Verifier[confirmation]
	resources []resource[C]
	kinds     map[string]resource[C]
	own       []*declared[C]
	declared  map[string]*declared[C]
	offered   map[string][]string // The tools that a kind offers, to check once all are known.
	waits     waits
	stopping  context.Context //nolint:containedctx // It ends when the web server stops.
	stop      context.CancelFunc
}

// Part is something that a Server offers, such as a Resource.
type Part[C Caller] interface{ addTo(s *Server[C]) error }

// New returns an error that names every declaration lacking a part.
func New[C Caller](settings Settings[C], parts ...Part[C]) (*Server[C], error) {
	if settings.Name == "" || settings.DB == nil || settings.Caller == nil {
		return nil, errors.New("mcp: Settings needs Name, DB and Caller")
	}
	if len(settings.Key) < sha256.Size {
		return nil, errors.New("mcp: Settings.Key needs at least 32 bytes")
	}
	if settings.Now == nil {
		settings.Now = time.Now
	}
	settings.MaxMessage = cmp.Or(settings.MaxMessage, 1<<20)
	settings.CallTime = cmp.Or(settings.CallTime, time.Minute)
	s := &Server[C]{settings: settings, kinds: map[string]resource[C]{}, declared: map[string]*declared[C]{}, offered: map[string][]string{}, waits: waits{actors: map[string]int{}}}
	// #nosec G118 -- The first wait gives s.stop to the web server.
	s.stopping, s.stop = context.WithCancel(context.Background())
	var err error
	if s.hashKey, err = signed.DeriveKey(settings.Key, "mcp-digest"); err != nil {
		return nil, err
	}
	if s.cursors, err = signed.New[cursor]("mcp-cursor", settings.Key); err != nil {
		return nil, err
	}
	if s.confirms, err = signed.New[confirmation]("mcp-confirm", settings.Key); err != nil {
		return nil, err
	}
	var problems []error
	for _, part := range parts {
		if err := part.addTo(s); err != nil {
			problems = append(problems, fmt.Errorf("mcp: %w", err))
		}
	}
	if err := errors.Join(append(problems, s.missing()...)...); err != nil {
		return nil, err
	}
	return s, nil
}

// maxList is the most names that a call can list.
const maxList = 50

// missing are the writes that a kind offers and nothing declares.
func (s *Server[C]) missing() []error {
	var problems []error
	for _, kind := range sortedKeys(s.offered) {
		for _, name := range s.offered[kind] {
			if d := s.declared[name]; d == nil || d.Reads || d.reads != "" {
				problems = append(problems, fmt.Errorf("mcp: resource %q offers %q, which isn't a write on no one record", kind, name))
			}
		}
	}
	return problems
}

// digest is the same for the same value, whatever order its fields came in. The key
// keeps anyone from guessing a short value from its digest in the logs.
func (s *Server[C]) digest(value any) (string, error) {
	data, err := encode(value)
	if err != nil {
		return "", err
	}
	sum := hmac.New(sha256.New, s.hashKey)
	sum.Write(data)
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// tool is what an agent can call. It is made for one caller.
type tool[C Caller] struct {
	Name, Description string
	Input             *schema
	// These tell the agent's client what to ask its user about.
	Reads, Destructive, Idempotent, Outside bool
	// Time is how long it can take, if that is more than CallTime.
	Time time.Duration
	run  func(ctx context.Context, who C, in sent) (any, error)
}

// sent is what came with a call.
type sent struct {
	args map[string]any
	// canAsk says that the client can put a question to the person. State and reply are what
	// it returns with their answer.
	canAsk       bool
	state, reply string
}

// visible are the resources that a caller may read.
func (s *Server[C]) visible(who C) []resource[C] {
	var list []resource[C]
	for _, res := range s.resources {
		if who.Allows(res.scope()) {
			list = append(list, res)
		}
	}
	return list
}

// readable leaves out the refs of kinds that a caller can't read.
func (s *Server[C]) readable(who C, links map[string]string) map[string]string {
	list := map[string]string{}
	for name, ref := range links {
		kind, _, _ := strings.Cut(ref, ":")
		if res := s.kinds[kind]; res == nil || who.Allows(res.scope()) {
			list[name] = ref
		}
	}
	return list
}

// lookup returns a kind of record that a caller may read.
func (s *Server[C]) lookup(who C, kind string) (resource[C], error) {
	res := s.kinds[kind]
	if res != nil && !who.Allows(res.scope()) {
		return nil, &Error{Code: Forbidden, Message: "reading " + kind + " needs the " + res.scope() + " scope"}
	}
	return res, nil
}

// resolve reads a ref, or a key by itself.
func (s *Server[C]) resolve(ctx context.Context, who C, text, at string) (resource[C], string, error) {
	text = strings.TrimSpace(text)
	if kind, key, named := strings.Cut(text, ":"); named {
		if res, err := s.lookup(who, kind); err != nil {
			return nil, "", err
		} else if key = strings.TrimSpace(key); res != nil && key != "" {
			return res, key, nil
		}
	}
	return s.guess(ctx, who, text, at)
}

// guess finds the only kind of record that a key without its kind can belong to.
func (s *Server[C]) guess(ctx context.Context, who C, text, at string) (resource[C], string, error) {
	var matches, existing []resource[C]
	for _, res := range s.visible(who) {
		if bare := res.about().Bare; bare != nil && bare.MatchString(text) {
			matches = append(matches, res)
		}
	}
	if len(matches) == 1 {
		return matches[0], text, nil
	}
	if len(matches) == 0 {
		return nil, "", &Error{Code: InvalidParams, Message: strconv.Quote(text) + " isn't a ref: write kind:key", Pointer: at}
	}
	for _, res := range matches {
		_, err := res.locate(ctx, s.settings.DB, who, text)
		if err == nil {
			existing = append(existing, res)
		} else if !gone(err) {
			return nil, "", err
		}
	}
	if len(existing) == 1 {
		return existing[0], text, nil
	}
	message := strconv.Quote(text) + " names more than one record"
	if len(existing) == 0 {
		message, existing = "no record has the key "+strconv.Quote(text), matches
	}
	var fix []Call
	for _, res := range existing {
		fix = append(fix, Call{"get", map[string]any{"ref": Ref(res.about().Kind, text)}})
	}
	return nil, "", &Error{Code: InvalidParams, Message: message + "; name its kind", Pointer: at, Fix: fix}
}

// tools are what a caller can use now.
func (s *Server[C]) tools(who C) []*tool[C] {
	var list []*tool[C]
	for _, c := range s.own {
		if c.refusal(who) == "" {
			list = append(list, &c.tool)
		}
	}
	visible := s.visible(who)
	if len(visible) == 0 {
		return list
	}
	list = append(list, s.getTool(visible))
	if eachKind(visible, listed) != "" {
		list = append(list, s.findTool(visible))
	}
	if eachKind(visible, func(res resource[C]) []string { return res.about().Until }) != "" {
		list = append(list, s.waitTool(visible))
	}
	return list
}

// eachKind writes a list for a description, as in order(state,q) item(state).
func eachKind[C Caller](resources []resource[C], names func(resource[C]) []string) string {
	var list []string
	for _, res := range resources {
		if of := names(res); of != nil {
			list = append(list, res.about().Kind+"("+strings.Join(of, ",")+")")
		}
	}
	return strings.Join(list, " ")
}

func listed[C Caller](res resource[C]) []string {
	if res.filters() == nil {
		return nil
	}
	return append([]string{}, sortedKeys(res.filters().Properties)...)
}

func (s *Server[C]) findTool(visible []resource[C]) *tool[C] {
	var kinds []string
	for _, res := range visible {
		if res.filters() != nil {
			kinds = append(kinds, res.about().Kind)
		}
	}
	return &tool[C]{Name: "find", Reads: true, Idempotent: true,
		Description: "List or search one resource's records, 25 to a page. Filters per resource: " + eachKind(visible, listed) +
			". Each row is a short summary with its ref; get the ref for detail. Pass next_cursor back as cursor for the next page.",
		Input: inputs(map[string]*schema{
			"resource": {Type: "string", Enum: kinds},
			"filter":   {Type: "object", Description: "filter name to value; see the list above"},
			"sort":     {Type: "string", Description: "a sort the resource names; defaults to its first"},
			"limit":    {Type: "integer", Minimum: new(1), Maximum: new(maxLimit)},
			"cursor":   {Type: "string"},
		}, "resource"),
		run: func(ctx context.Context, who C, in sent) (any, error) {
			args := in.args
			filter, _ := args["filter"].(map[string]any)
			q, err := into[query](args)
			if err != nil {
				return nil, err
			}
			q.Filter = filter // Its numbers stay as they were sent.
			res, err := s.lookup(who, q.Resource)
			if err != nil {
				return nil, err
			}
			return res.find(ctx, s, who, q)
		}}
}

func (s *Server[C]) getTool(visible []resource[C]) *tool[C] {
	description := "Read one record by ref: its state, fields, related refs, and the actions it offers now, each a call ready to send or the reason it's blocked."
	includes := eachKind(visible, func(res resource[C]) []string {
		if names := res.includes(); len(names) > 0 {
			return names
		}
		return nil
	})
	if includes != "" {
		description += " include adds detail, per resource: " + includes + "."
	}
	return &tool[C]{Name: "get", Reads: true, Idempotent: true, Description: description,
		Input: inputs(map[string]*schema{"ref": {Type: "string"}, "include": {Type: "array", Items: &schema{Type: "string"}, MaxItems: new(maxList)}}, "ref"),
		run: func(ctx context.Context, who C, in sent) (any, error) {
			args := in.args
			q, err := into[struct {
				Ref     string   `json:"ref"`
				Include []string `json:"include"`
			}](args)
			if err != nil {
				return nil, err
			}
			res, key, err := s.resolve(ctx, who, q.Ref, "/ref")
			if err != nil {
				return nil, err
			}
			return res.get(ctx, s, who, key, q.Include)
		}}
}
