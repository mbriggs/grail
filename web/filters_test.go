package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
)

type filterController struct {
	Controller
	trace *[]string
	stop  string
}

func (c *filterController) log(s string) { *c.trace = append(*c.trace, s) }

func (c *filteredCatalog) page(context.Context) (string, error) {
	c.log("action")
	return c.Request.PathValue("value"), nil
}

func (c *filteredCatalog) update(context.Context) (Response, error) {
	c.log("action")
	return func(w http.ResponseWriter) error { _, err := w.Write([]byte("ok")); return err }, nil
}

type testFilter = Filter[*filterController]

func beforeStep(name string) testFilter {
	return testFilter{Name: name, Before: func(c *filterController, _ context.Context) (Response, error) {
		c.log(name)
		if c.stop == name {
			return Head(403), nil
		}
		return nil, nil
	}}
}

func aroundStep(name string) testFilter {
	return testFilter{Name: name, Around: func(c *filterController, _ context.Context, next func() error) error {
		c.log("+" + name)
		defer c.log("-" + name)
		return next()
	}}
}

var filterTraces = []struct {
	action, stop string
	trace        string
	status       int
}{
	{action: "index", stop: "", status: 200, trace: "+outer +inner action observe -inner audit -outer"},
	{action: "show", stop: "", status: 200, trace: "+outer authenticate +inner load action observe -inner audit -outer"},
	{action: "update", stop: "", status: 200, trace: "+outer authenticate +inner load authorize action observe -inner audit -outer"},
	{action: "update", stop: "authenticate", status: 403, trace: "+outer authenticate -outer"},
	{action: "update", stop: "load", status: 403, trace: "+outer authenticate +inner load -inner -outer"},
	{action: "update", stop: "authorize", status: 403, trace: "+outer authenticate +inner load authorize -inner -outer"},
}

type FilterParent struct {
	Controller
	trace *[]string
	stop  string
}

func (c *FilterParent) log(s string) {
	*c.trace = append(*c.trace, s)
	h := c.Header()
	h.Set("X-Trace", strings.TrimSpace(h.Get("X-Trace")+" "+s))
}
func (*FilterParent) Filters() Filters[*FilterParent] {
	return Filters[*FilterParent]{
		{Around: func(c *FilterParent, _ context.Context, next func() error) error {
			c.log("+outer")
			defer c.log("-outer")
			return next()
		}},
		{Name: "authenticate", Before: func(c *FilterParent, _ context.Context) (Response, error) { return c.check("authenticate") }},
		{After: func(c *FilterParent, _ context.Context) error { c.log("audit"); return nil }},
	}
}
func (c *FilterParent) check(s string) (Response, error) {
	c.log(s)
	if c.stop == s {
		return Head(http.StatusForbidden), nil
	}
	return nil, nil
}

type filteredCatalog struct{ FilterParent }

func (*filteredCatalog) Filters() Filters[*filteredCatalog] {
	return Filters[*filteredCatalog]{
		{Skip: "authenticate", Only: []string{"Index"}},
		{Around: func(c *filteredCatalog, _ context.Context, next func() error) error {
			c.log("+inner")
			defer c.log("-inner")
			return next()
		}},
		{Before: func(c *filteredCatalog, _ context.Context) (Response, error) { return c.check("load") }, Except: []string{"Index"}},
		{Before: func(c *filteredCatalog, _ context.Context) (Response, error) { return c.check("authorize") }, Only: []string{"Update"}},
		{After: func(c *filteredCatalog, _ context.Context) error { c.log("observe"); return nil }},
	}
}

func TestFilterTraces(t *testing.T) {
	page := Page("catalog/show", (*filteredCatalog).page)
	views, err := LoadViews(fstest.MapFS{"catalog/show.html.grail": {Data: []byte("{{ data }}")}}, page)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range filterTraces {
		t.Run(tc.action+"/"+tc.stop, func(t *testing.T) {
			t.Parallel()
			var trace []string
			base := filteredCatalog{FilterParent{Controller: Controller{Views: views}, stop: tc.stop, trace: &trace}}
			actions := BindActions(base, Methods[*filteredCatalog]{Index: page.Run, Show: page.Run, Update: (*filteredCatalog).update})
			handler := map[string]http.HandlerFunc{"index": actions.Index, "show": actions.Show, "update": actions.Update}[tc.action]
			mux := http.NewServeMux()
			mux.HandleFunc("/products/{value}", handler)
			mux.HandleFunc("/alias/{value}", handler)
			for _, path := range []string{"/products/ok", "/alias/ok"} {
				trace = nil
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
				if w.Code != tc.status || w.Result().Header.Get("X-Trace") != tc.trace || strings.Join(trace, " ") != tc.trace || (w.Body.String() == "ok") != (tc.status == 200) {
					t.Fatal(path, w.Code, trace, w.Body)
				}
			}
		})
	}
}

func TestRailsFilterTraces(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	var input [][2]string
	for _, tc := range filterTraces {
		input = append(input, [2]string{tc.action, tc.stop})
	}
	var data bytes.Buffer
	if err := json.NewEncoder(&data).Encode(input); err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/actionpack/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionview/lib", "testdata/filters.rb")
	cmd.Stdin = &data
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var traces []struct {
		Header string
		Trace  []string
		Status int
	}
	if err := json.Unmarshal(out, &traces); err != nil || len(traces) != len(filterTraces) {
		t.Fatal(err, string(out))
	}
	for i, tc := range filterTraces {
		if traces[i].Status != tc.status || traces[i].Header != tc.trace || strings.Join(traces[i].Trace, " ") != tc.trace {
			t.Fatal(tc, traces[i])
		}
	}
}

func TestFilterSelectors(t *testing.T) {
	for _, entry := range []testFilter{
		{}, {Skip: "missing"}, beforeStep("parent"), {Skip: "parent", Only: []string{"typo"}},
		{Skip: "parent", Except: []string{}}, {Skip: "parent", Only: []string{"show"}, Except: []string{"show"}},
	} {
		if _, err := compileFilters([]string{"show"}, nil, []testFilter{beforeStep("parent")}, []testFilter{entry}); err == nil {
			t.Fatal(entry.Name)
		}
	}
	if _, err := compileFilters[*filterController]([]string{"show", "show"}, nil); err == nil {
		t.Fatal("duplicate action")
	}
}

// Each mistake says what to change, and where an inherited name comes from.
func TestFilterMistakes(t *testing.T) {
	parents := []filterParent{{name: "desk.BaseController"}}
	for want, group := range map[string][]testFilter{
		`"parent" already comes from desk.BaseController`: {beforeStep("parent")},
		`two filters are named "own"`:                     {beforeStep("own"), beforeStep("own")},
		`can't skip "missing"`:                            {{Skip: "missing"}},
		`"parent" can't have a name and skip "parent"`:    {{Name: "parent", Skip: "parent"}},
		`"x" needs exactly one of Before, After, Around,`: {{Name: "x"}},
	} {
		_, err := compileFilters([]string{"show"}, parents, []testFilter{beforeStep("parent")}, group)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}

func TestFilterPrefix(t *testing.T) {
	for _, stop := range []string{"auth", "cancel", "failure", ""} {
		t.Run(stop, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fault := errors.New("session store")
			var trace []string
			chain := []testFilter{beforeStep("auth"), {Before: func(c *filterController, _ context.Context) (Response, error) {
				c.log("load")
				switch stop {
				case "cancel":
					cancel()
				case "failure":
					return nil, fault
				}
				return nil, nil
			}}, aroundStep("outer")}
			act := filtered(chain, func(c *filterController, _ context.Context) (Response, error) {
				c.log("action")
				return Head(204), nil
			})
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
			err := Dispatch(w, r, filterController{trace: &trace, stop: stop}, act)
			status, want := 200, "auth load"
			var wantErr error
			switch stop {
			case "auth":
				status, want = 403, "auth"
			case "cancel":
				wantErr = context.Canceled
			case "failure":
				wantErr = fault
			default:
				status, want = 204, "auth load +outer action -outer"
			}
			if !errtree.Exact(err, wantErr) || w.Code != status || strings.Join(trace, " ") != want {
				t.Fatal(err, w, trace)
			}
		})
	}
}

func TestControllerHeaders(t *testing.T) {
	chain := []testFilter{
		{Before: func(c *filterController, _ context.Context) (Response, error) {
			c.Header().Add("Vary", "Accept")
			c.Header().Set("X-Stage", "before")
			if c.stop == "halt" {
				return c.Redirect("/login"), nil
			}
			return nil, nil
		}},
		{Around: func(c *filterController, _ context.Context, next func() error) error {
			err := next()
			c.Header().Add("Vary", "Origin")
			return err
		}},
		{After: func(c *filterController, _ context.Context) error {
			if c.Header().Get("X-Stage") != "render" {
				t.Fatal("after did not see staged response")
			}
			c.Header().Del("X-Stage")
			c.Header().Add("Set-Cookie", "after=1")
			return nil
		}},
	}
	action := filtered(chain, func(c *filterController, _ context.Context) (Response, error) {
		c.Header().Add("Set-Cookie", "action=1")
		return func(w http.ResponseWriter) error {
			if w.Header().Get("X-Stage") != "before" {
				t.Fatal("missing before header")
			}
			w.Header().Set("X-Stage", "render")
			w.WriteHeader(201)
			w.Header().Set("X-Stage", "late")
			return nil
		}, nil
	})
	for _, stop := range []string{"halt", "continue"} {
		w := httptest.NewRecorder()
		w.Header().Add("Set-Cookie", "outer=1")
		w.Header().Set("X-Stage", "outer")
		if err := Dispatch(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), filterController{stop: stop}, action); err != nil {
			t.Fatal(err)
		}
		h := w.Result().Header
		status, stage := 201, ""
		cookies := []string{"outer=1", "action=1", "after=1"}
		vary := []string{"Accept", "Origin"}
		if stop == "halt" {
			status, stage = 302, "before"
			cookies = cookies[:1]
			vary = vary[:1]
		}
		if w.Code != status || h.Get("X-Stage") != stage ||
			!slices.Equal(h.Values("Set-Cookie"), cookies) || !slices.Equal(h.Values("Vary"), vary) {
			t.Fatal(w.Code, h)
		}
	}
}

func TestFilterFailures(t *testing.T) {
	fault := errors.New("broken")
	for _, at := range []string{"lookup", "action", "render", "after", "status", "nil"} {
		for _, panics := range []bool{false, true} {
			if panics && (at == "status" || at == "nil") {
				continue
			}
			t.Run(at, func(t *testing.T) {
				var trace []string
				base := filterController{trace: &trace}
				fail := func(where string) error {
					if where != at {
						return nil
					}
					if panics {
						panic(fault)
					}
					return fault
				}
				chain := []testFilter{
					aroundStep("outer"),
					{Before: func(c *filterController, _ context.Context) (Response, error) {
						c.Header().Del("X-Outer")
						c.Header().Add("Set-Cookie", "lookup=1")
						return nil, fail("lookup")
					}},
					aroundStep("inner"),
					{After: func(c *filterController, _ context.Context) error {
						c.Header().Add("Set-Cookie", "after=1")
						return fail("after")
					}},
				}
				act := filtered(chain, func(c *filterController, ctx context.Context) (Response, error) {
					if at == "nil" {
						return nil, nil
					}
					return func(w http.ResponseWriter) error {
						w.Header().Set("Set-Cookie", "private=1")
						w.Header().Set("Location", "/secret")
						if at == "status" {
							w.WriteHeader(101)
						}
						_, _ = w.Write([]byte("partial"))
						return fail("render")
					}, fail("action")
				})
				w := httptest.NewRecorder()
				w.Header().Set("X-Outer", "kept")
				var err error
				var caught bool
				func() {
					defer func() {
						if got := recover(); got != nil {
							if cause, ok := got.(error); !panics || !ok || !errtree.Exact(cause, fault) {
								t.Fatal(got)
							}
							caught = true
							err = fault
						}
					}()
					err = Dispatch(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), base, act)
				}()
				want := []string{"+outer", "+inner", "-inner", "-outer"}
				if at == "lookup" {
					want = []string{"+outer", "-outer"}
				}
				if caught != panics || err == nil || at != "status" && at != "nil" && !errtree.Exact(err, fault) || !slices.Equal(trace, want) || w.Body.Len() != 0 || len(w.Header()) != 1 || w.Header().Get("X-Outer") != "kept" {
					t.Fatal(err, trace, w)
				}
			})
		}
	}
}

func TestFilterContinuation(t *testing.T) {
	failure := errors.New("render")
	cleanup := errors.New("cleanup")
	inner := func() error { return failure }
	if err := runAround(func(next func() error) error { _ = next(); return nil }, inner); !errtree.Exact(err, failure) {
		t.Fatal(err)
	}
	if err := runAround(func(next func() error) error { _ = next(); return cleanup }, inner); !errors.Is(err, failure) || !errors.Is(err, cleanup) {
		t.Fatal(err)
	}
	catch := func(next func() error) error {
		defer func() {
			if v := recover(); v != "render" {
				t.Errorf("caught %v, want render", v)
			}
		}()
		return next()
	}
	if err := runAround(catch, func() error { panic("render") }); !errors.Is(err, errFilterNext) {
		t.Fatal(err)
	}

	var retained func() error
	calls := 0
	run := func() error { calls++; return nil }
	err := runAround(func(next func() error) error { retained = next; return next() }, run)
	if err != nil || !errors.Is(retained(), errFilterNext) || calls != 1 {
		t.Fatal(err, calls)
	}
	err = runAround(func(next func() error) error { _ = next(); _ = next(); return nil }, run)
	if !errors.Is(err, errFilterNext) || calls != 2 {
		t.Fatal(err, calls)
	}
	err = runAround(func(next func() error) error { return nil }, run)
	if !errors.Is(err, errFilterNext) || calls != 2 {
		t.Fatal(err, calls)
	}
	err = runAround(func(next func() error) error { return sql.ErrConnDone }, run)
	//nolint:errorlint // A Rescue and a disconnect need the error itself.
	if err != sql.ErrConnDone || calls != 2 {
		t.Fatal(err, calls)
	}
}

func TestFilterEarlyReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := httptest.NewRecorder()
		started, release := make(chan struct{}), make(chan struct{})
		out := make(chan error, 1)
		act := filtered([]testFilter{{Around: func(_ *filterController, _ context.Context, next func() error) error {
			go func() {
				if err := next(); err != nil {
					t.Error(err)
				}
			}()
			<-started
			return nil
		}}}, func(*filterController, context.Context) (Response, error) {
			return func(w http.ResponseWriter) error {
				w.Header().Set("Set-Cookie", "private=1")
				close(started)
				<-release
				_, err := w.Write([]byte("private"))
				return err
			}, nil
		})
		go func() {
			out <- Dispatch(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), filterController{}, act)
		}()
		synctest.Wait()
		if len(out) != 0 {
			t.Fatal("dispatch returned while rendering")
		}
		close(release)
		if err := <-out; !errors.Is(err, errFilterNext) || len(w.Header()) != 0 || w.Body.Len() != 0 {
			t.Fatal(err, w)
		}
	})
}
