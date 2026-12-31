package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/deverror"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/report"
)

type (
	brokenError  struct{}
	loopError    struct{ next error }
	wideError    struct{}
	silentError  struct{ error }
	endlessError struct{}
	mutedError   struct{ error }
	crowdError   []error
	countedError struct{ asked *int }
)

func (brokenError) Error() string   { panic("no text") }
func (brokenError) Unwrap() error   { panic("no cause") }
func (brokenError) Is(error) bool   { panic("no match") }
func (mutedError) Error() string    { panic("no text") }
func (m mutedError) Unwrap() error  { return m.error }
func (*loopError) Error() string    { return "loop" }
func (l *loopError) Unwrap() error  { return l.next }
func (endlessError) Error() string  { return "endless" }
func (endlessError) Unwrap() error  { return fmt.Errorf("%w", fmt.Errorf("%w", endlessError{})) }
func (wideError) Error() string     { return "wide" }
func (wideError) Unwrap() []error   { return make([]error, 100) }
func (s silentError) Unwrap() error { return s.error }

func (crowdError) Error() string     { return "crowd" }
func (c crowdError) Unwrap() []error { return c }
func (c countedError) Error() string { *c.asked++; return "one" }

func TestCauses(t *testing.T) {
	t.Parallel()
	_, missing := os.Open(filepath.Join(t.TempDir(), "none"))
	base := errors.New("disk full")
	loop := &loopError{}
	loop.next = loop
	fork := &loopError{}
	fork.next = errors.Join(fork, base)
	bare := base
	for range maxCauses + 5 {
		bare = fmt.Errorf("%w", bare)
	}
	deep := base
	for range maxCauses + 5 {
		deep = fmt.Errorf("again: %w", deep)
	}
	for name, tc := range map[string]struct {
		err  error
		want string
		more bool
	}{
		"plain":            {err: base, want: "disk full|*errors.errorString||0"},
		"wrapped":          {err: fmt.Errorf("save product: %w", fmt.Errorf("insert: %w", base)), want: "save product|*fmt.wrapError||0\ninsert|*fmt.wrapError||0\ndisk full|*errors.errorString||0"},
		"text on each end": {err: fmt.Errorf("save (%w) failed", base), want: "save (disk full) failed|*fmt.wrapError||0\ndisk full|*errors.errorString||0"},
		"sentinel":         {err: fmt.Errorf("find: %w", sql.ErrNoRows), want: "find|*fmt.wrapError||0\nsql: no rows in result set|*errors.errorString|sql.ErrNoRows|0"},
		"its own Is":       {err: errors.Unwrap(missing), want: errors.Unwrap(missing).Error() + "|syscall.Errno|fs.ErrNotExist|0"},
		"unexported type":  {err: context.DeadlineExceeded, want: "context deadline exceeded|context.deadlineExceededError|context.DeadlineExceeded|0"},
		"no added text":    {err: fmt.Errorf("%w", errors.Join(base, nil)), want: "disk full|*errors.errorString||0"},
		"silent type":      {err: silentError{base}, want: "|web.silentError||0\ndisk full|*errors.errorString||0"},
		"joined":           {err: fmt.Errorf("save: %w", errors.Join(base, fmt.Errorf("close: %w", base))), want: "save|*fmt.wrapError||0\n|*errors.joinError||0 0/2\ndisk full|*errors.errorString||1 1/0\nclose|*fmt.wrapError||1 2/0\ndisk full|*errors.errorString||1"},
		// The operation is only in the text, because errors.Is can't find it.
		"rollback": {err: &errtree.RollbackError{OpErr: sql.ErrNoRows, RollbackErr: base}, want: "rollback failed: disk full (operation: sql: no rows in result set)|*record.RollbackError||0\ndisk full|*errors.errorString||0"},
		// A dropped wrapper passes its branch on to the error inside it.
		"wrapped branch":     {err: errors.Join(base, fmt.Errorf("%w", base)), want: "|*errors.joinError||0 0/2\ndisk full|*errors.errorString||1 1/0\ndisk full|*errors.errorString||1 2/0"},
		"broken methods":     {err: brokenError{}, want: "[its Error method panicked]|web.brokenError||0"},
		"cycle":              {err: loop, want: "loop|*web.loopError||0 cut", more: true},
		"cycle in a join":    {err: fork, want: "loop|*web.loopError||0\n|*errors.joinError||0 0/2 cut\ndisk full|*errors.errorString||1 2/0", more: true},
		"many bare wrappers": {err: bare, want: "disk full|*errors.errorString||0"},
		"nil":                {},
	} {
		found, more := causesOf(tc.err)
		lines := make([]string, 0, len(found))
		for _, c := range found {
			lines = append(lines, strings.TrimSuffix(fmt.Sprintf("%s|%s|%s|%d %d/%d", c.Message, c.Type, c.Name, c.Depth, c.Branch, c.Joined), " 0/0"))
			if c.Cut {
				lines[len(lines)-1] += " cut"
			}
		}
		if got := strings.Join(lines, "\n"); got != tc.want || more != tc.more {
			t.Errorf("%s: %t\ngot  %s\nwant %s", name, more, got, tc.want)
		}
	}
	if found, more := causesOf(deep); len(found) != maxCauses || !more || !found[maxCauses-1].Cut || found[0].Cut {
		t.Error("did not limit a deep chain", len(found), more)
	}
	if found, more := causesOf(errors.Join(slices.Repeat([]error{base}, 100)...)); len(found) != maxCauses || !more || found[0].Joined != 100 || !found[0].Cut || found[maxCauses-1].Cut {
		t.Error("did not limit a wide join", len(found), more)
	}
	endless := fmt.Errorf("%w", endlessError{})
	if found, more := causesOf(endless); len(found) == 0 || !more || !found[len(found)-1].Cut {
		t.Error("lost an endless chain", len(found), more)
	}
	if found, _ := causesOf(wideError{}); len(found) != 1 {
		t.Error("counted empty causes", len(found))
	}
	// Errors past the limit aren't asked for their text.
	asked := 0
	wide := make([]error, 1000)
	for i := range wide {
		wide[i] = countedError{&asked}
	}
	if found, more := causesOf(crowdError(wide)); !more || len(found) != maxCauses || found[0].Message != "crowd" || asked >= maxCauses {
		t.Error("inspected errors that it doesn't list", asked, len(found))
	}
	for _, s := range sentinels {
		if found, _ := causesOf(s.err); found[0].Name != s.name || path.Base(s.pkg) != strings.Split(s.name, ".")[0] {
			t.Errorf("%s: %+v", s.name, found[0])
		}
	}
	var open *fs.PathError
	if found, _ := causesOf(missing); !errors.As(missing, &open) || found[0].Type != "*fs.PathError" || found[0].Package != "io/fs" {
		t.Errorf("%+v", found)
	}
}

// Each entry says where its own words are in the whole message.
func TestCausePlaces(t *testing.T) {
	t.Parallel()
	full := errors.New("disk full")
	for name, tc := range map[string]struct {
		err  error
		want []int
	}{
		"wrapped":          {fmt.Errorf("save: %w", fmt.Errorf("insert: %w", full)), []int{0, 6, 14}},
		"text on each end": {fmt.Errorf("save (%w) failed", full), []int{0, 6}},
		"joined":           {fmt.Errorf("save: %w", errors.Join(errors.New("disk full\nextra"), full)), []int{0, 6, 6, 22}},
		"unclear":          {fmt.Errorf("disk full: %w again", full), []int{0, -1}},
		"inside unclear":   {fmt.Errorf("a: disk full, a: %w!", fmt.Errorf("a: %w", full)), []int{0, -1, -1}},
	} {
		found, _ := causesOf(tc.err)
		got := make([]int, 0, len(found))
		for _, c := range found {
			got = append(got, c.At)
			if c.At >= 0 && !strings.HasPrefix(tc.err.Error()[c.At:], c.Message) {
				t.Errorf("%s: %q is not at %d", name, c.Message, c.At)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

// Reports leave out what a panic held unless it is an error, whichever goroutine it began on.
func TestPanicReports(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		value any
		want  string
	}{
		"text":                {"a secret", "web: panic of type string"},
		"text, raised again":  {&report.Panic{Value: "a secret", Stack: []byte("the first stack")}, "web: panic of type string"},
		"error":               {errors.New("disk full"), "disk full"},
		"error, raised again": {&report.Panic{Value: errors.New("disk full"), Stack: []byte("the first stack")}, "disk full"},
	} {
		var events []report.Event
		h := reportErrors(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(tc.value) }), nil)
		ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { events = append(events, e) })
		func() {
			defer func() {
				if v := recover(); v != tc.value {
					t.Errorf("%s: the server got %v", name, v)
				}
			}()
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/", nil))
		}()
		if len(events) != 1 || events[0].Message() != tc.want || strings.Contains(events[0].Err.Error(), "secret") {
			t.Errorf("%s: reported %v", name, events)
			continue
		}
		if again := strings.Contains(name, "again"); again != (string(events[0].Stack) == "the first stack") {
			t.Errorf("%s: reported the stack %s", name, events[0].Stack)
		}
	}
}

// A returned error and a panic both carry the chain, but only to the
// development server.
func TestAttachedCauses(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	err := fmt.Errorf("find: %w", sql.ErrTxDone)
	mux.HandleFunc("GET /error", func(w http.ResponseWriter, r *http.Request) { Failure(w, r, err) })
	mux.HandleFunc("GET /panic", func(http.ResponseWriter, *http.Request) { panic(err) })
	mux.HandleFunc("GET /again", func(http.ResponseWriter, *http.Request) {
		panic(&report.Panic{Value: err, Stack: []byte("the first stack")})
	})
	broken := fmt.Errorf("find: %w", sql.ErrTxDone)
	mux.HandleFunc("GET /broken", func(w http.ResponseWriter, r *http.Request) { Failure(w, r, mutedError{broken}) })
	h, buildErr := App{Env: func(key string) string { return map[string]string{deverror.Env: "run"}[key] }}.Handler(mux)
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	for _, path := range []string{"/error", "/panic", "/again", "/broken"} {
		for _, sent := range []string{"run", "guess"} {
			r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
			r.Header.Set(deverror.Token, sent)
			w := httptest.NewRecorder()
			func() {
				defer func() { _ = recover() }()
				h.ServeHTTP(w, r)
			}()
			d, ok := deverror.Take(w.Header())
			if ok != (sent == "run") || ok && (len(d.Causes) < 2 || d.Title != map[bool]string{true: "Panic", false: "Application error"}[path == "/panic" || path == "/again"] || d.Causes[len(d.Causes)-1].Name != "sql.ErrTxDone") {
				t.Errorf("%s %s: %t %+v", path, sent, ok, d.Causes)
			}
			if ok && path == "/again" && (d.Message != err.Error() || d.Stack != "the first stack") {
				t.Errorf("a panic that was raised again shows %q at %q", d.Message, d.Stack)
			}
		}
	}
}
