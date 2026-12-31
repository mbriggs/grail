// Package report delivers errors to subscribers configured on a context.
// Start a Scope for each independent request or execution attempt.
package report

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"github.com/mbriggs/grail/internal/errtree"
)

// Single reports whether err has one unbranched chain of at most 64 errors.
// Use it when an application joins independent failures. A single-child
// join is a wrapper. Nil, rollback failures, cycles and deeper chains
// return false. Grail transactions already isolate rollback failures for
// errors.Is and errors.As.
func Single(err error) bool { return errtree.Single(err, nil) }

// IsOnly reports whether err has a single cause chain and matches target
// under errors.Is. It rejects joined failures even if one matches target.
func IsOnly(err, target error) bool { return Single(err) && errors.Is(err, target) }

type Severity string

const (
	Info    Severity = "info"
	Warning Severity = "warning"
	Error   Severity = "error"
)

type Fields map[string]string

// Filter common credential fields before delivery. Applications should also
// use WithMiddleware for domain-specific fields and avoid secrets in errors.
func safeField(key, value string) string {
	key = strings.ToLower(key)
	for _, part := range []string{"password", "passwd", "cookie", "token", "secret", "authorization", "api_key", "api-key", "apikey", "reset_key", "database_url", "private_key"} {
		if strings.Contains(key, part) {
			return "[FILTERED]"
		}
	}
	return value
}

// Options describes one occurrence. By default it is a handled warning.
type Options struct {
	Fields    Fields
	Severity  Severity
	Source    string
	Stack     []byte // Where the error happened, if not here.
	Unhandled bool
}

// Event carries the original error and the reporting stack. Both may contain
// sensitive information. Each subscriber owns its Fields and Stack copies. Stack is where a
// recovered panic happened, or Options.Stack, and otherwise where the error was reported.
type Event struct {
	Err      error
	Fields   Fields
	Severity Severity
	Source   string
	Stack    []byte
	Handled  bool
}

// Message is the error's text without the stacks of panics.
func (e Event) Message() string {
	text := e.Err.Error()
	for _, p := range panics(e.Err) {
		text = strings.ReplaceAll(text, "\n"+string(p.Stack), "")
	}
	return text
}

// Panic is a panic in application code that Grail recovered, such as one in a job. Its
// text ends with the stack. The value isn't in the error's chain, so a panic with an error
// is never taken for that error.
type Panic struct {
	Value any
	Stack []byte
}

func (p *Panic) Error() string { return fmt.Sprintf("%v\n%s", p.Value, p.Stack) }

// panics lists those with a stack in an error, the first cause of a join first.
func panics(err error) []*Panic {
	var found []*Panic
	causes, _ := errtree.Identities(err)
	for _, cause := range slices.Backward(causes) { // The walk takes the last cause first.
		//nolint:errorlint // One node of the bounded walk. errors.As would follow a cycle.
		if p, ok := cause.(*Panic); ok && len(p.Stack) > 0 {
			found = append(found, p)
		}
	}
	return found
}

// stackOf is where the first panic in an error happened, or else where it is reported.
func stackOf(err error) []byte {
	if found := panics(err); len(found) > 0 {
		return slices.Clone(found[0].Stack)
	}
	return debug.Stack()
}

// Subscriber runs synchronously and may be called concurrently.
type Subscriber func(context.Context, Event)

// Middleware enriches or redacts the merged fields before delivery.
type Middleware func(context.Context, Event) Fields

type registration struct {
	send Subscriber
	name string
}
type settings struct {
	fields      Fields
	subscribers []registration
	middleware  []Middleware
	debugErrors bool
}
type configKey struct{}
type scopeKey struct{}
type deliveringKey struct{}

func config(ctx context.Context) settings {
	cfg, _ := ctx.Value(configKey{}).(settings)
	return cfg
}

// WithSubscriber registers or replaces a named subscriber in this context.
// Pass nil to disable that subscriber for a child operation, including one that
// WithDefaultSubscriber would add.
func WithSubscriber(ctx context.Context, name string, send Subscriber) context.Context {
	cfg := config(ctx)
	cfg.subscribers = slices.Clone(cfg.subscribers)
	for i, r := range cfg.subscribers {
		if r.name == name {
			cfg.subscribers[i].send = send
			return context.WithValue(ctx, configKey{}, cfg)
		}
	}
	cfg.subscribers = append(cfg.subscribers, registration{name: name, send: send})
	return context.WithValue(ctx, configKey{}, cfg)
}

// WithDefaultSubscriber registers a subscriber unless this context already has one of
// that name, or has disabled it. Subscribers with other names don't matter.
func WithDefaultSubscriber(ctx context.Context, name string, send Subscriber) context.Context {
	if slices.ContainsFunc(config(ctx).subscribers, func(r registration) bool { return r.name == name }) {
		return ctx
	}
	return WithSubscriber(ctx, name, send)
}

// WithMiddleware appends a field filter. A nil filter leaves the context
// unchanged. A registered filter that panics still clears the fields.
func WithMiddleware(ctx context.Context, m Middleware) context.Context {
	if m == nil {
		return ctx
	}
	cfg := config(ctx)
	cfg.middleware = append(slices.Clip(cfg.middleware), m)
	return context.WithValue(ctx, configKey{}, cfg)
}

// WithFields adds context shared by reports in a child operation.
func WithFields(ctx context.Context, fields Fields) context.Context {
	cfg := config(ctx)
	cfg.fields = merge(cfg.fields, fields)
	return context.WithValue(ctx, configKey{}, cfg)
}

// WithoutField removes an inherited field when starting unrelated work.
// It leaves subscribers and redaction middleware in place.
func WithoutField(ctx context.Context, key string) context.Context {
	cfg := config(ctx)
	if _, ok := cfg.fields[key]; !ok {
		return ctx
	}
	cfg.fields = maps.Clone(cfg.fields)
	delete(cfg.fields, key)
	return context.WithValue(ctx, configKey{}, cfg)
}

func merge(base, additional Fields) Fields {
	result := make(Fields, len(base)+len(additional))
	maps.Copy(result, base)
	maps.Copy(result, additional)
	return result
}

func (s settings) enabled() bool {
	return slices.ContainsFunc(s.subscribers, func(r registration) bool { return r.send != nil })
}

// Enabled reports whether this context has a destination.
func Enabled(ctx context.Context) bool {
	return config(ctx).enabled()
}

type scope struct {
	seen      map[error]bool // true for reported roots, false for their causes
	unhandled *scope
	mu        sync.Mutex
}

// Scope isolates duplicate suppression. Subscriber registrations and fields
// are inherited. A long-lived parent never retains the child's errors.
func Scope(ctx context.Context) context.Context {
	return context.WithValue(ctx, scopeKey{}, &scope{})
}

func (s *scope) first(err error) bool {
	if s == nil {
		return true
	}
	objects, chain := errtree.Identities(err)
	s.mu.Lock()
	defer s.mu.Unlock()
	pointer := reflect.ValueOf(err).Kind() == reflect.Pointer
	if pointer {
		if _, seen := s.seen[err]; seen {
			return false
		}
	}
	// Follow single wrappers back to a previously reported root. Stop at
	// a join with multiple branches, which may introduce a new failure.
	for _, e := range objects[:chain] {
		if s.seen[e] {
			return false
		}
	}
	if s.seen == nil {
		s.seen = make(map[error]bool)
	}
	for _, e := range objects {
		if _, exists := s.seen[e]; !exists {
			s.seen[e] = false
		}
	}
	if pointer {
		s.seen[err] = true
	}
	return true
}

// Send suppresses duplicate reports within a scope. An unhandled occurrence
// still reports after a handled occurrence. Options.Fields override inherited fields.
// A nil error, absent subscriber or recursive report is a no-op.
func Send(ctx context.Context, err error, opts Options) {
	if err == nil || ctx.Value(deliveringKey{}) != nil {
		return
	}
	cfg := config(ctx)
	if !cfg.enabled() {
		return
	}
	defer func() {
		if recover() != nil {
			slog.ErrorContext(ctx, "error reporting failed")
		}
	}()
	s, _ := ctx.Value(scopeKey{}).(*scope)
	if s != nil && opts.Unhandled {
		s.first(err)
		s.mu.Lock()
		if s.unhandled == nil {
			s.unhandled = &scope{}
		}
		next := s.unhandled
		s.mu.Unlock()
		s = next
	}
	if !s.first(err) {
		return
	}
	ctx = context.WithValue(context.WithoutCancel(ctx), deliveringKey{}, true)
	if opts.Source == "" {
		opts.Source = "application"
	}
	if opts.Severity == "" {
		opts.Severity = Warning
		if opts.Unhandled {
			opts.Severity = Error
		}
	}
	stack := slices.Clone(opts.Stack)
	if len(stack) == 0 {
		stack = stackOf(err)
	}
	e := Event{Err: err, Handled: !opts.Unhandled, Severity: opts.Severity, Source: opts.Source, Fields: merge(cfg.fields, opts.Fields), Stack: stack}
	for _, m := range cfg.middleware {
		e.Fields = m.apply(ctx, e)
	}
	for _, r := range cfg.subscribers {
		if r.send == nil {
			continue
		}
		copy := e
		copy.Fields = maps.Clone(e.Fields)
		for k, v := range copy.Fields {
			copy.Fields[k] = safeField(k, v)
		}
		copy.Stack = slices.Clone(e.Stack)
		r.deliver(ctx, copy)
	}
}

// A failed redactor can leave sensitive or partially edited fields behind.
// Give the next middleware a fresh map and keep delivering the original error.
func (m Middleware) apply(ctx context.Context, e Event) (fields Fields) {
	defer func() {
		if recover() != nil {
			slog.ErrorContext(ctx, "error reporting middleware panicked")
		}
		if fields == nil {
			fields = make(Fields)
		}
	}()
	return m(ctx, e)
}

func (r registration) deliver(ctx context.Context, e Event) {
	defer func() {
		if recover() != nil {
			slog.ErrorContext(ctx, "error subscriber panicked", "subscriber", r.name)
		}
	}()
	r.send(ctx, e)
}

// Record reports an unhandled error and returns it unchanged.
func Record(ctx context.Context, err error) error {
	Send(ctx, err, Options{Unhandled: true})
	return err
}

// WithEnvironment configures Log for the supplied environment. Only
// GRAIL_ENV=development with GRAIL_DEBUG_ERRORS=1 enables raw error text,
// which can contain secrets.
func WithEnvironment(ctx context.Context, getenv func(string) string) context.Context {
	cfg := config(ctx)
	debug := getenv != nil && getenv("GRAIL_ENV") == "development" && getenv("GRAIL_DEBUG_ERRORS") == "1"
	if cfg.debugErrors == debug {
		return ctx
	}
	cfg.debugErrors = debug
	return context.WithValue(ctx, configKey{}, cfg)
}

// Log emits the error type, the types it wraps, a database code, the source,
// disposition and explicitly allowed fields.
// See WithEnvironment for private development diagnostics.
func Log(logger *slog.Logger, keys ...string) Subscriber {
	keys = slices.Clone(keys)
	return func(ctx context.Context, e Event) {
		l := logger
		if l == nil {
			l = slog.Default()
		}
		level := slog.LevelWarn
		switch e.Severity {
		case Error:
			level = slog.LevelError
		case Info:
			level = slog.LevelInfo
		case Warning:
			// Keep the default, also used for unknown levels.
		}
		attrs := []slog.Attr{slog.String("source", e.Source), slog.Bool("handled", e.Handled), slog.String("error_type", fmt.Sprintf("%T", e.Err))}
		if e.Err != nil {
			attrs = appendCauses(attrs, e.Err)
			if config(ctx).debugErrors {
				attrs = append(attrs, slog.String("error", e.Err.Error()))
			}
		}
		for _, key := range keys {
			if v, ok := e.Fields[key]; ok {
				attrs = append(attrs, slog.String(key, safeField(key, v)))
			}
		}
		l.LogAttrs(ctx, level, "application error", attrs...)
	}
}

// appendCauses names what fmt.Errorf and errors.Join wrapped, and the first database code.
// Neither can hold a message. Reuse the bounded walk so that a cyclic wrapper can't hang.
func appendCauses(attrs []slog.Attr, err error) []slog.Attr {
	var types []string
	var code slog.Attr
	errtree.Each(err, func(cause error) {
		name := fmt.Sprintf("%T", cause)
		wrapper := strings.HasPrefix(name, "*fmt.wrapError") || name == "*errors.joinError"
		if !wrapper && !slices.Contains(types, name) && len(types) < 8 {
			types = append(types, name)
		}
		if code.Key == "" {
			code = databaseCode(cause)
		}
	})
	// The type of err itself is in the entry already.
	if len(types) > 0 && (len(types) > 1 || types[0] != fmt.Sprintf("%T", err)) {
		attrs = append(attrs, slog.String("cause_types", strings.Join(types, " ")))
	}
	if code.Key != "" {
		attrs = append(attrs, code)
	}
	return attrs
}

// databaseCode reads PostgreSQL's and SQLite's codes, which both drivers have on pointers.
func databaseCode(cause error) slog.Attr {
	//nolint:errorlint // Inspect one node of the bounded walk. errors.As would traverse cycles.
	switch e := cause.(type) {
	case interface{ SQLState() string }:
		if state := e.SQLState(); sqlState.MatchString(state) {
			return slog.String("sqlstate", state)
		}
	case interface{ Code() int }:
		return slog.Int("error_code", e.Code())
	}
	return slog.Attr{}
}

var sqlState = regexp.MustCompile(`^[0-9A-Z]{5}$`)
