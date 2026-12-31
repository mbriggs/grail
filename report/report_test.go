package report

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mbriggs/grail/internal/errtree"
	"os"
	"syscall"
)

func checkRecord(t *testing.T, ctx context.Context, err error) {
	t.Helper()
	if got := Record(ctx, err); !errtree.Exact(got, err) {
		t.Errorf("Record changed error %T to %T", err, got)
	}
}

func TestSubscribers(t *testing.T) {
	fields := Fields{"tenant": "store", "request": "parent"}
	ctx := WithFields(t.Context(), fields)
	fields["tenant"] = "changed"
	ctx = WithMiddleware(ctx, func(_ context.Context, e Event) Fields {
		e.Fields["request"] += "!"
		return e.Fields
	})
	ctx = WithMiddleware(ctx, nil)
	ctx = WithSubscriber(ctx, "first", func(ctx context.Context, e Event) {
		e.Fields["tenant"] = "mutated"
		clear(e.Stack)
		Send(ctx, errors.New("recursive"), Options{})
		panic("subscriber failure")
	})
	var events []Event
	ctx = WithSubscriber(ctx, "capture", func(_ context.Context, e Event) { events = append(events, e) })
	ctx = Scope(ctx)
	cause := errors.New("private")
	err := fmt.Errorf("wrapper: %w", cause)
	Send(ctx, err, Options{Source: "billing", Fields: Fields{"request": "child"}})
	Send(ctx, cause, Options{})
	checkRecord(t, ctx, err)
	if len(events) != 2 {
		t.Fatal(len(events))
	}
	e := events[0]
	if !errtree.Exact(e.Err, err) || e.Fields["request"] != "child!" || e.Fields["tenant"] != "store" || e.Source != "billing" || !e.Handled || e.Severity != Warning || !bytes.Contains(e.Stack, []byte("TestSubscribers")) {
		t.Fatal(e)
	}
	ctx = WithSubscriber(ctx, "first", nil)
	disabled := WithSubscriber(ctx, "capture", nil)
	if Enabled(disabled) {
		t.Fatal("subscriber remains")
	}
	Send(disabled, errors.New("ignored"), Options{})
	checkRecord(t, Scope(ctx), cause)
	Send(ctx, nil, Options{})
	if len(events) != 3 || events[2].Handled || events[2].Severity != Error || events[2].Source != "application" || events[2].Fields["request"] != "parent!" {
		t.Fatal(events)
	}
}

type sliceError []string

func (sliceError) Error() string { return "slice" }

type circular struct{}

func (c *circular) Unwrap() error { return c }
func (c *circular) Error() string { return "cycle" }

// A tracker shows where a panic happened, and not where it was reported.
func TestPanicStack(t *testing.T) {
	var got []Event
	ctx := WithSubscriber(t.Context(), "capture", func(_ context.Context, e Event) { got = append(got, e) })
	cause := errors.New("private")
	crash := &Panic{Value: cause, Stack: []byte("goroutine 1 [running]:\nshop.sell()")}
	for _, err := range []error{crash, fmt.Errorf("job panic: %w", crash), errors.Join(errors.New("first"), fmt.Errorf("job policy panic: %w", crash)), errors.New("plain")} {
		Send(ctx, err, Options{})
	}
	second := &Panic{Value: "again", Stack: []byte("goroutine 2 [running]:")}
	both := Event{Err: errors.Join(fmt.Errorf("job panic: %w", crash), second, second)}
	if string(stackOf(both.Err)) != string(crash.Stack) || both.Message() != "job panic: private\nagain\nagain" {
		t.Errorf("%q", both.Message())
	}
	for i, message := range []string{"private", "job panic: private", "first\njob policy panic: private", "plain"} {
		if at, want := string(got[i].Stack), i < 3; (at == string(crash.Stack)) != want || got[i].Message() != message {
			t.Errorf("%q at %s", got[i].Message(), at)
		}
	}
	if !bytes.Contains(stackOf(&Panic{Value: "bare"}), []byte("TestPanicStack")) {
		t.Error("no stack at all")
	}
	if errors.Is(crash, cause) || (Event{Err: errors.New("two\nlines")}).Message() != "two\nlines" {
		t.Error("a panic passes for its value, or a line went")
	}
	got = got[:4]
	Send(WithMiddleware(ctx, func(_ context.Context, e Event) Fields { clear(e.Stack); return nil }), crash, Options{})
	if crash.Stack[0] != 'g' {
		t.Error("a filter changed the panic")
	}
	loop := &cycle{}
	loop.error = loop
	Send(ctx, loop, Options{})
	if len(got) != 6 {
		t.Error("lost an error that wraps itself")
	}
}

type cycle struct{ error }

func (c *cycle) Error() string { return "cycle" }
func (c *cycle) Unwrap() error { return c.error }

func TestScopeConcurrency(t *testing.T) {
	var count atomic.Int32
	ctx := Scope(WithSubscriber(t.Context(), "count", func(context.Context, Event) { count.Add(1) }))
	a, b := errors.New("a"), errors.New("b")
	err := errors.Join(a, b)
	var wg sync.WaitGroup
	for range 80 {
		wg.Go(func() { Send(ctx, err, Options{}) })
	}
	wg.Wait()
	checkRecord(t, ctx, a)
	checkRecord(t, ctx, b)
	if count.Load() != 3 {
		t.Fatal(count.Load())
	}
	for range 6 {
		wg.Go(func() { checkRecord(t, Scope(ctx), err) })
	}
	wg.Wait()
	nonComparable := sliceError{"non-comparable"}
	if got := Record(ctx, nonComparable); !reflect.DeepEqual(got, nonComparable) {
		t.Fatalf("changed non-comparable error: %#v", got)
	}
	checkRecord(t, ctx, &circular{})
	if count.Load() != 11 {
		t.Fatal(count.Load())
	}
}

type stateFailure struct{}

func (*stateFailure) Error() string    { return "constraint failed" }
func (*stateFailure) SQLState() string { return "23505" }

type codeFailure struct{}

func (*codeFailure) Error() string { return "database busy" }
func (*codeFailure) Code() int     { return 5 }

func TestSafeLogging(t *testing.T) {
	t.Setenv("GRAIL_ENV", "development")
	t.Setenv("GRAIL_DEBUG_ERRORS", "1")
	var buf bytes.Buffer
	ctx := WithSubscriber(t.Context(), "log", Log(slog.New(slog.NewJSONHandler(&buf, nil)), "queue"))
	Send(ctx, errors.New("private exception"), Options{Severity: Info, Fields: Fields{"queue": "mail", "secret": "private"}})
	if s := buf.String(); strings.Contains(s, "private") || !strings.Contains(s, `"queue":"mail"`) || !strings.Contains(s, `"level":"INFO"`) {
		t.Fatal(s)
	}
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	for _, level := range []Severity{Warning, "other"} {
		buf.Reset()
		Log(logger)(ctx, Event{Severity: level, Err: errors.New("private")})
		if !strings.Contains(buf.String(), `"level":"WARN"`) {
			t.Fatalf("unexpected log level for %q: %s", level, buf.String())
		}
	}
	for _, tc := range []struct {
		env, debug string
		verbose    bool
	}{
		{"", "1", false}, {"production", "1", false}, {"test", "1", false},
		{"development", "", false}, {"development", "true", false}, {"development", "1", true},
	} {
		env := map[string]string{"GRAIL_ENV": tc.env, "GRAIL_DEBUG_ERRORS": tc.debug}
		buf.Reset()
		local := WithEnvironment(WithSubscriber(t.Context(), "log", Log(logger)), func(key string) string { return env[key] })
		Send(local, fmt.Errorf("save item: %w", &stateFailure{}), Options{Unhandled: true})
		Send(local, fmt.Errorf("retry: %w", &codeFailure{}), Options{Fields: Fields{"detail": "unselected"}})
		Send(local, &circular{}, Options{})
		text := buf.String()
		for _, value := range []string{`"cause_types":"*report.stateFailure"`, `"sqlstate":"23505"`, `"cause_types":"*report.codeFailure"`, `"error_code":5`} {
			if !strings.Contains(text, value) {
				t.Errorf("environment %q debug %q: missing %s: %s", tc.env, tc.debug, value, text)
			}
		}
		for _, value := range []string{`"error":"save item: constraint failed"`, `"error":"retry: database busy"`, `"error":"cycle"`} {
			if strings.Contains(text, value) != tc.verbose {
				t.Errorf("environment %q debug %q: unexpected diagnostics for %q: %s", tc.env, tc.debug, value, text)
			}
		}
		if strings.Contains(text, "unselected") || strings.Count(text, "error_type") != 3 {
			t.Errorf("unexpected fields: %s", text)
		}
	}
}

func TestReporterHistory(t *testing.T) {
	const want = "true warning application.active_job child\nfalse error application parent\n"
	if got := ReporterHistory(t); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func ReporterHistory(t *testing.T) string {
	t.Helper()
	var got strings.Builder
	ctx := WithFields(t.Context(), Fields{"request": "parent"})
	ctx = Scope(WithSubscriber(ctx, "capture", func(_ context.Context, e Event) {
		fmt.Fprintln(&got, e.Handled, e.Severity, e.Source, e.Fields["request"])
	}))
	cause := errors.New("original")
	wrapper := fmt.Errorf("wrapper: %w", cause)
	Send(ctx, wrapper, Options{Source: "application.active_job", Fields: Fields{"request": "child"}})
	Send(ctx, wrapper, Options{})
	Send(ctx, cause, Options{})
	checkRecord(t, ctx, errors.New("failure"))
	return got.String()
}

func TestPropagationOrder(t *testing.T) {
	cause := errors.New("cause")
	other := errors.New("other")
	wrap := func(err error) error { return fmt.Errorf("outer: %w", err) }
	for _, tc := range []struct {
		name     string
		sequence []error
		want     int
	}{
		{"outward", []error{cause, wrap(cause), wrap(errors.Join(cause, nil))}, 1},
		{"inward", []error{wrap(cause), cause}, 1},
		{"new_branch", []error{cause, wrap(errors.Join(cause, other)), other}, 2},
		{"shared_sentinel", []error{wrap(cause), wrap(cause)}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			ctx := Scope(WithSubscriber(t.Context(), "count", func(context.Context, Event) { count++ }))
			for _, err := range tc.sequence {
				checkRecord(t, ctx, err)
			}
			if count != tc.want {
				t.Fatalf("got %d reports, want %d", count, tc.want)
			}
		})
	}
}

func TestFailedFieldFilter(t *testing.T) {
	for _, mode := range []string{"panic", "nil"} {
		t.Run(mode, func(t *testing.T) {
			ctx := WithFields(Scope(t.Context()), Fields{"private": "sensitive"})
			ctx = WithMiddleware(ctx, func(_ context.Context, e Event) Fields {
				e.Fields["partial"] = "unfinished"
				if mode == "panic" {
					panic("redaction failed")
				}
				return nil
			})
			ctx = WithMiddleware(ctx, func(_ context.Context, e Event) Fields {
				e.Fields["safe"] = "added"
				return e.Fields
			})
			var events []Event
			ctx = WithSubscriber(ctx, "capture", func(_ context.Context, e Event) { events = append(events, e) })
			err := errors.New("original")
			checkRecord(t, ctx, err)
			checkRecord(t, ctx, err)
			if len(events) != 1 || !errtree.Exact(events[0].Err, err) || len(events[0].Fields) != 1 || events[0].Fields["safe"] != "added" {
				t.Fatal(events)
			}
		})
	}
}

func TestIsOnly(t *testing.T) {
	stale := errors.New("stale")
	edit := fmt.Errorf("save: %w", errors.Join(stale, nil))
	if !IsOnly(edit, stale) || IsOnly(edit, errors.New("stale")) || IsOnly(nil, nil) {
		t.Fatal("expected only the wrapped sentinel to match")
	}
	for _, other := range []error{errors.New("rollback"), stale} {
		if IsOnly(fmt.Errorf("edit: %w", errors.Join(edit, other)), stale) {
			t.Fatal("accepted a second failure")
		}
	}
}

func TestSingle(t *testing.T) {
	var err error = sliceError{"rejected"}
	if !Single(fmt.Errorf("save: %w", errors.Join(err, nil))) {
		t.Fatal("singleton join is a wrapper")
	}
	fork := errors.Join(err, errors.New("rollback"))
	if Single(nil) || Single(&circular{}) || Single(errors.Join(fmt.Errorf("save: %w", fork))) {
		t.Fatal("accepted missing, cyclic or branching cause")
	}
	for range 63 {
		err = errors.Join(err)
	}
	if !Single(err) || Single(errors.Join(err)) {
		t.Fatal("expected a 64-node limit")
	}
}

func TestCanceledDeliveryEscalation(t *testing.T) {
	type key struct{}
	var events []Event
	ctx := WithSubscriber(context.WithValue(t.Context(), key{}, "kept"), "capture", func(ctx context.Context, e Event) {
		if ctx.Err() != nil || ctx.Value(key{}) != "kept" {
			t.Errorf("delivery context: %v", ctx.Err())
		}
		events = append(events, e)
	})
	ctx, cancel := context.WithCancel(Scope(ctx))
	cancel()
	err := errors.New("failure")
	Send(ctx, err, Options{})
	for range 2 {
		if got := Record(ctx, err); !errors.Is(got, err) {
			t.Fatal(got)
		}
	}
	if len(events) != 2 || !events[0].Handled || events[1].Handled {
		t.Fatalf("events: %+v", events)
	}
}

func TestCredentialFields(t *testing.T) {
	fields := Fields{"Set-Cookie": "private", "Authorization": "private", "access_token": "private", "tenant": "shop"}
	ctx := WithSubscriber(t.Context(), "capture", func(_ context.Context, e Event) {
		for k, v := range e.Fields {
			if k != "tenant" && v != "[FILTERED]" {
				t.Error(k)
			}
		}
		if e.Fields["tenant"] != "shop" {
			t.Error("lost tenant")
		}
	})
	Send(ctx, errors.New("problem"), Options{Fields: fields})
	if fields["Authorization"] != "private" {
		t.Error("modified caller fields")
	}
}

func TestDefaultSubscriber(t *testing.T) {
	var got []string
	to := func(name string) Subscriber {
		return func(context.Context, Event) { got = append(got, name) }
	}
	for name, test := range map[string]struct {
		ctx  func() context.Context
		want []string
	}{
		"nothing yet": {func() context.Context { return t.Context() }, []string{"default"}},
		"another":     {func() context.Context { return WithSubscriber(t.Context(), "tracker", to("tracker")) }, []string{"tracker", "default"}},
		"replaced":    {func() context.Context { return WithSubscriber(t.Context(), "log", to("own")) }, []string{"own"}},
		"disabled":    {func() context.Context { return WithSubscriber(t.Context(), "log", nil) }, nil},
		"back again": {func() context.Context {
			return WithSubscriber(WithSubscriber(t.Context(), "log", nil), "log", to("own"))
		}, []string{"own"}},
	} {
		got = nil
		ctx := WithDefaultSubscriber(test.ctx(), "log", to("default"))
		Send(ctx, errors.New("failed"), Options{})
		if !slices.Equal(got, test.want) || Enabled(ctx) != (len(test.want) > 0) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Some causes are values and not pointers, such as a timeout or a full disk.
func TestLogNamesValueCauses(t *testing.T) {
	var buf bytes.Buffer
	ctx := WithSubscriber(t.Context(), "log", Log(slog.New(slog.NewJSONHandler(&buf, nil))))
	Send(ctx, fmt.Errorf("save: %w", context.DeadlineExceeded), Options{})
	Send(ctx, fmt.Errorf("save: %w", &os.PathError{Op: "write", Path: "private", Err: syscall.ENOSPC}), Options{})
	for _, want := range []string{`"cause_types":"context.deadlineExceededError"`, `"cause_types":"*fs.PathError syscall.Errno"`} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("no %s in %s", want, &buf)
		}
	}
	if strings.Contains(buf.String(), "private") {
		t.Error(buf.String())
	}
}
