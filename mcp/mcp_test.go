package mcp_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mbriggs/grail/mcp"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
	grailweb "github.com/mbriggs/grail/web"
)

type caller struct {
	name   string
	scopes []string
}

func (c caller) Actor() string            { return c.name }
func (c caller) Allows(scope string) bool { return slices.Contains(c.scopes, scope) }

type order struct{ Number, Owner, State string }

type orderFilter struct {
	State string `json:"state,omitempty" enum:"open,paid,failed"`
}

type fakeDB struct{ record.DB }

type shop struct {
	mu     sync.Mutex
	orders map[string]order
	loads  int
	load   func(ctx context.Context) error
}

func (s *shop) resource() mcp.Resource[caller, order, orderFilter] {
	return mcp.Resource[caller, order, orderFilter]{
		About: mcp.About{Kind: "order", Description: "An order", Key: "the order number", Shape: regexp.MustCompile(`\A[A-Z0-9]+\z`), Bare: regexp.MustCompile(`\A[A-Z][0-9]+\z`),
			Until: []string{"paid", "failed"}, Failed: []string{"failed"}, Sorts: []string{"number"}},
		Scope: "orders.read",
		Load: func(ctx context.Context, _ record.DB, who caller, key string) (order, error) {
			s.mu.Lock()
			s.loads++
			s.mu.Unlock()
			if s.load != nil {
				if err := s.load(ctx); err != nil {
					return order{}, err
				}
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			o, ok := s.orders[key]
			if !ok || o.Owner != who.name {
				return order{}, sql.ErrNoRows
			}
			return o, nil
		},
		List: func(_ context.Context, _ record.DB, who caller, f orderFilter, p mcp.Page) ([]order, int64, error) {
			var mine []order
			for _, number := range slices.Sorted(maps.Keys(s.orders)) {
				if o := s.orders[number]; o.Owner == who.name && (f.State == "" || o.State == f.State) {
					mine = append(mine, o)
				}
			}
			from := min(p.Offset, len(mine))
			return mine[from:min(from+p.Limit, len(mine))], int64(len(mine)), nil
		},
		KeyOf: func(o order) string { return o.Number }, State: func(o order) string { return o.State },
		Summary: func(o order) any { return map[string]any{"number": o.Number} },
		Fields:  func(context.Context, record.DB, caller, order) (any, error) { return map[string]any{"total": 12}, nil },
		Links:   func(order) map[string]string { return map[string]string{"refund": "refund:R1", "self": "order:A1"} },
		Includes: []mcp.Include[caller, order]{{Name: "lines", Build: func(_ context.Context, _ record.DB, who caller, _ order) (any, error) {
			return []string{who.name}, nil
		}}},
	}
}

type refundFilter struct{}

func refunds() mcp.Resource[caller, order, refundFilter] {
	return mcp.Resource[caller, order, refundFilter]{
		About: mcp.About{Kind: "refund", Description: "A refund", Key: "its number", Shape: regexp.MustCompile(`\A[A-Z0-9]+\z`), Bare: regexp.MustCompile(`\A[A-Z][0-9]+\z`)},
		Scope: "refunds.read",
		Load: func(_ context.Context, _ record.DB, _ caller, key string) (order, error) {
			return order{Number: key}, nil
		},
		KeyOf: func(o order) string { return o.Number }, Summary: func(order) any { return struct{}{} },
		Fields: func(context.Context, record.DB, caller, order) (any, error) { return struct{}{}, nil },
	}
}

type whoKey struct{}

func settings() mcp.Settings[caller] {
	return mcp.Settings[caller]{Name: "shop", Version: "1", Instructions: "Start with find.", Key: bytes.Repeat([]byte("k"), 32), DB: fakeDB{},
		Caller: func(ctx context.Context) (caller, error) {
			who, ok := ctx.Value(whoKey{}).(caller)
			if !ok {
				return caller{}, errors.New("no caller")
			}
			return who, nil
		},
		Forbid: func(w http.ResponseWriter, _ *http.Request, scopes ...string) bool {
			if slices.Contains(scopes, "refunds.read") {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "needs "+strings.Join(scopes, " "))
			return true
		}}
}

func serve(t testing.TB, set mcp.Settings[caller], parts ...mcp.Part[caller]) *mcp.Server[caller] {
	t.Helper()
	server, err := mcp.New(set, parts...)
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func ann(scopes ...string) caller { return caller{"ann", scopes} }

type answer struct {
	Status int
	Header http.Header
	Body   string
	Result struct {
		Content           []struct{ Text string }
		StructuredContent map[string]any
		IsError           bool
		Tools             []struct {
			Name, Description string
			InputSchema       struct {
				Properties map[string]struct{ Enum []string }
			}
		}
	}
	Error *struct {
		Code    int
		Message string
	}
	Text map[string]any
}

func send(t testing.TB, h http.Handler, who caller, body string, header ...string) answer {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	for pair := range slices.Chunk(header, 2) {
		r.Header.Set(pair[0], pair[1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), whoKey{}, who)))
	a := answer{Status: w.Code, Header: w.Header(), Body: w.Body.String()}
	_ = json.Unmarshal(w.Body.Bytes(), &a)
	if len(a.Result.Content) > 0 {
		if err := json.Unmarshal([]byte(a.Result.Content[0].Text), &a.Text); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

func call(t testing.TB, h http.Handler, who caller, tool, args string, header ...string) answer {
	t.Helper()
	return send(t, h, who, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`, header...)
}

func newShop() *shop {
	return &shop{orders: map[string]order{"A1": {"A1", "ann", "open"}, "A2": {"A2", "ann", "paid"}, "A3": {"A3", "ann", "failed"}, "B1": {"B1", "bob", "open"}}}
}

func TestReads(t *testing.T) {
	server := serve(t, settings(), newShop().resource(), refunds())
	who := ann("orders.read")
	list := call(t, server, who, "find", `{"resource":"order","limit":2}`)
	if list.Text["total"] != 3.0 || len(list.Text["rows"].([]any)) != 2 || list.Header.Get("Cache-Control") != "no-store" {
		t.Fatal(list.Body, list.Header)
	}
	next := list.Text["next_cursor"].(string)
	if rest := call(t, server, who, "find", `{"resource":"order","cursor":"`+next+`"}`); len(rest.Text["rows"].([]any)) != 1 || rest.Text["next_cursor"] != nil {
		t.Fatal(rest.Body)
	}
	for name, bad := range map[string]answer{
		"another's": call(t, server, caller{"bob", who.scopes}, "find", `{"resource":"order","cursor":"`+next+`"}`),
		"other":     call(t, server, who, "find", `{"resource":"order","filter":{"state":"open"},"cursor":"`+next+`"}`),
		"forged":    call(t, server, who, "find", `{"resource":"order","cursor":"eyJvIjo5fQ"}`),
	} {
		if bad.Text["pointer"] != "/cursor" {
			t.Error(name, bad.Body)
		}
	}
	got := call(t, server, who, "get", `{"ref":"order:A1","include":["lines"]}`)
	links := got.Text["refs"].(map[string]any)
	if got.Text["ref"] != "order:A1" || got.Text["state"] != "open" || links["refund"] != nil || links["self"] == nil || got.Text["lines"].([]any)[0] != "ann" {
		t.Fatal(got.Body)
	}
	// Another user's order looks the same as none.
	theirs, none := call(t, server, who, "get", `{"ref":"order:B1"}`), call(t, server, who, "get", `{"ref":"order:B9"}`)
	if !theirs.Result.IsError || strings.ReplaceAll(theirs.Body, "B1", "B9") != none.Body {
		t.Fatal(theirs.Body, none.Body)
	}
}

func TestArguments(t *testing.T) {
	server := serve(t, settings(), newShop().resource())
	for args, pointer := range map[string]string{
		`{}`:                               "/",
		`{"resource":"thing"}`:             "/resource",
		`{"resource":"order","limit":0}`:   "/limit",
		`{"resource":"order","limit":1.5}`: "/limit",
		`{"resource":"order","filter":{"state":"x"}}`: "/filter/state",
		`{"resource":"order","filter":{"nope":1}}`:    "/filter/nope",
		`{"resource":"order","sort":"x"}`:             "/sort",
	} {
		if a := call(t, server, ann("orders.read"), "find", args); a.Text["pointer"] != pointer || a.Text["code"] != "invalid_params" || !a.Result.IsError {
			t.Error(args, a.Body)
		}
	}
	if a := call(t, server, ann("orders.read"), "get", `[]`); a.Error == nil || a.Error.Code != -32602 {
		t.Error(a.Body)
	}
}

func TestScopes(t *testing.T) {
	s := newShop()
	server := serve(t, settings(), s.resource(), refunds())
	tools := func(who caller) string {
		var names []string
		for _, tool := range send(t, server, who, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Result.Tools {
			names = append(names, tool.Name)
			if tool.Name == "get" && strings.Contains(tool.Description, "order") != who.Allows("orders.read") {
				t.Error("get describes a hidden kind:", tool.Description)
			}
		}
		return strings.Join(names, ",")
	}
	if a, b, c := tools(ann("orders.read")), tools(ann("refunds.read")), tools(ann()); a != "find,get,wait" || b != "get" || c != "" {
		t.Fatal(a, b, c)
	}
	who := ann("refunds.read")
	for tool, args := range map[string]string{"find": `{"resource":"order"}`, "get": `{"ref":"order:A1"}`, "wait": `{"refs":["refund:R1","order:A1"],"until":["paid"]}`} {
		if a := call(t, server, who, tool, args); a.Status != http.StatusForbidden || a.Body != "needs orders.read" {
			t.Error(tool, a.Status, a.Body)
		}
	}
	// A key without its kind is looked for only where the caller may read.
	if a := call(t, server, who, "get", `{"ref":"A1"}`); a.Text["ref"] != "refund:A1" || s.loads != 0 {
		t.Error(a.Body, s.loads)
	}
	// Forbid can't help with this one, so the agent reads why.
	if a := call(t, server, ann("orders.read"), "get", `{"ref":"refund:R1"}`); a.Status != http.StatusOK || a.Text["code"] != "forbidden" {
		t.Error(a.Status, a.Body)
	}
}

func TestMessages(t *testing.T) {
	server := serve(t, settings(), newShop().resource())
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for name, test := range map[string]struct {
		body   string
		status int
		header []string
	}{
		"ping":      {ping, 200, nil},
		"JSON only": {ping, 200, []string{"Accept", "application/json"}},
		"notice":    {`{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202, nil},
		"batch":     {`[` + ping + `]`, 400, []string{"Mcp-Protocol-Version", "2025-03-26"}},
		"broken":    {`{"jsonrpc"`, 400, nil},
		"twice":     {`{"jsonrpc":"2.0","id":1,"method":"ping","method":"tools/list"}`, 400, nil},
		"large":     {`{"x":"` + strings.Repeat("a", 1<<20) + `"}`, 413, nil},
		"web page":  {ping, 403, []string{"Origin", "https://example.com"}},
		"form":      {ping, 415, []string{"Content-Type", "text/plain"}},
	} {
		if a := send(t, server, ann(), test.body, test.header...); a.Status != test.status || a.Header.Get("Cache-Control") != "no-store" {
			t.Error(name, a.Status, a.Header, a.Body)
		}
	}
	w := httptest.NewRecorder()
	server.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/mcp", nil))
	if w.Code != 405 || w.Header().Get("Allow") != "POST" {
		t.Error(w.Code, w.Header())
	}
	// Older clients don't know structuredContent.
	for version, want := range map[string]bool{"2025-03-26": false, "2025-06-18": true} {
		if a := call(t, server, ann("orders.read"), "get", `{"ref":"order:A1"}`, "Mcp-Protocol-Version", version); (a.Result.StructuredContent != nil) != want {
			t.Error(version, a.Body)
		}
	}
	if a := send(t, server, caller{}, ping); a.Status != 500 {
		t.Error("a caller without a name got", a.Status)
	}
}

func TestFailures(t *testing.T) {
	var logs bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(before)
	s := newShop()
	server := serve(t, settings(), s.resource())
	var reported []error
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.ServeHTTP(w, r.WithContext(report.WithSubscriber(report.Scope(r.Context()), "test", func(_ context.Context, e report.Event) { reported = append(reported, e.Err) })))
	})
	for name, load := range map[string]func(context.Context) error{
		"error":  func(context.Context) error { return errors.New("secret") },
		"joined": func(context.Context) error { return errors.Join(sql.ErrNoRows, errors.New("rollback failed")) },
	} {
		s.load, reported = load, nil
		a := call(t, h, ann("orders.read"), "get", `{"ref":"order:A1"}`)
		if a.Error == nil || a.Error.Message != "Internal error" || strings.Contains(a.Body, "secret") || len(reported) != 1 {
			t.Error(name, a.Body, reported)
		}
	}
	s.load = func(context.Context) error { panic("broken") }
	w := httptest.NewRecorder()
	func() {
		defer func() {
			failure, ok := recover().(*report.Panic)
			if !ok || failure.Value != "broken" || !strings.Contains(string(failure.Stack), "mcp_test.go") || w.Body.Len() > 0 {
				t.Error("the request got", failure, w.Body)
			}
		}()
		r := httptest.NewRequestWithContext(context.WithValue(t.Context(), whoKey{}, ann("orders.read")), http.MethodPost, "/mcp",
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get","arguments":{"ref":"order:A1"}}}`))
		r.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(w, r)
	}()
	call(t, h, ann("orders.read"), "find", `{"resource":"ann@example.com"}`)
	if strings.Contains(logs.String(), "ann@example.com") || !strings.Contains(logs.String(), "order:A1") {
		t.Error(logs.String())
	}
}

// A client can leave before its tool panics. The request waits, so the panic isn't lost.
func TestLatePanic(t *testing.T) {
	ctx, leave := context.WithCancel(context.WithValue(t.Context(), whoKey{}, ann("orders.read")))
	server := serve(t, settings(), mcp.Read[caller, struct{}]{Tool: "slow", Description: "Is slow.", Scope: "orders.read",
		Run: func(ctx context.Context, _ record.DB, _ caller, _ struct{}) (any, error) {
			leave()
			<-ctx.Done()
			panic("broken")
		}})
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow","arguments":{}}}`))
	r.Header.Set("Content-Type", "application/json")
	defer func() {
		if failure, ok := recover().(*report.Panic); !ok || failure.Value != "broken" {
			t.Error("the request got", failure)
		}
	}()
	server.ServeHTTP(httptest.NewRecorder(), r)
}

func TestDeclarations(t *testing.T) {
	type bad struct {
		Nameless string
	}
	broken := newShop().resource()
	broken.Load, broken.Scope = nil, ""
	_, err := mcp.New(settings(), broken, newShop().resource(), newShop().resource(),
		mcp.Resource[caller, order, bad]{About: mcp.About{Kind: "bad", Description: "x", Key: "x", Shape: regexp.MustCompile(`x`), Sorts: []string{"x"}}, Scope: "x",
			Load: newShop().resource().Load, KeyOf: broken.KeyOf, Summary: broken.Summary, Fields: broken.Fields,
			List: func(context.Context, record.DB, caller, bad, mcp.Page) ([]order, int64, error) { return nil, 0, nil }})
	for _, want := range []string{`resource "order" needs Scope, Load`, `resource "order" is there twice`, `Nameless needs a name in JSON`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
}

func TestWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShop()
		set := settings()
		running := true
		set.WorkerRunning = func(context.Context, record.DB) (bool, error) { return running, nil }
		server := serve(t, set, s.resource())
		who := ann("orders.read")
		wait := func(args string) answer { return call(t, server, who, "wait", args) }
		started := time.Now()
		go func() {
			time.Sleep(3 * time.Second)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.orders["A1"] = order{"A1", "ann", "paid"}
		}()
		if a := wait(`{"refs":["order:A1"],"until":["paid"]}`); a.Text["reached"] != true || time.Since(started) != 4*time.Second {
			t.Error(a.Body, time.Since(started))
		}
		if a := wait(`{"refs":["order:A3"],"until":["paid"]}`); a.Text["failed"] == nil {
			t.Error(a.Body)
		}
		s.orders["A1"] = order{"A1", "ann", "open"}
		if a := wait(`{"refs":["order:A1"],"until":["paid"],"timeout_s":5}`); a.Text["timed_out"] != true || a.Result.IsError {
			t.Error(a.Body)
		}
		// A slow query is part of the time.
		s.load = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		started = time.Now()
		if a := wait(`{"refs":["order:A1"],"until":["paid"],"timeout_s":5}`); a.Text["code"] != "timeout" || time.Since(started) != 5*time.Second {
			t.Error(a.Body, time.Since(started))
		}
		s.load, running = nil, false
		if a := wait(`{"refs":["order:A1"],"until":["paid"]}`); a.Text["code"] != "no_worker" {
			t.Error(a.Body)
		}
		// A server with less time answers before that is up.
		running, set.CallTime = true, 10*time.Second
		if a := call(t, serve(t, set, s.resource()), who, "wait", `{"refs":["order:A1"],"until":["paid"]}`); a.Text["timed_out"] != true || a.Result.IsError {
			t.Error(a.Body)
		}
	})
}

// A reader who leaves isn't a failure, and one who runs out of time hears so.
func TestReadEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShop()
		s.load = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		server := serve(t, settings(), s.resource())
		reported := 0
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			server.ServeHTTP(w, r.WithContext(report.WithSubscriber(report.Scope(r.Context()), "test", func(context.Context, report.Event) { reported++ })))
		})
		if a := call(t, h, ann("orders.read"), "get", `{"ref":"order:A1"}`); a.Text["code"] != "timeout" || reported != 0 {
			t.Error(a.Body, reported)
		}
		ctx, leave := context.WithCancel(context.WithValue(t.Context(), whoKey{}, ann("orders.read")))
		time.AfterFunc(3*time.Second, leave)
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get","arguments":{"ref":"order:A1"}}}`))
		r.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(httptest.NewRecorder(), r)
		if synctest.Wait(); reported != 0 {
			t.Error("reported a client that left")
		}
	})
}

// A short call can't ask for a lot of work.
func TestLongLists(t *testing.T) {
	s, built := newShop(), 0
	r := s.resource()
	r.Includes[0].Build = func(context.Context, record.DB, caller, order) (any, error) { built++; return built, nil }
	server := serve(t, settings(), r)
	if a := call(t, server, ann("orders.read"), "get", `{"ref":"order:A1","include":["lines","lines"]}`); a.Text["lines"] != 1.0 || built != 1 {
		t.Error(a.Body, built)
	}
	many := `["x"` + strings.Repeat(`,"x"`, 50) + `]`
	for tool, args := range map[string]string{"get": `{"ref":"order:A1","include":` + many + `}`, "wait": `{"refs":["order:A1"],"until":` + many + `}`} {
		if a := call(t, server, ann("orders.read"), tool, args); !strings.Contains(a.Body, "at most 50 items") {
			t.Error(tool, a.Body)
		}
	}
}

// A key can be the name of a kind that the caller can't read.
func TestKeyLikeKind(t *testing.T) {
	tag := refunds()
	tag.Kind, tag.Scope, tag.Bare, tag.Shape = "tag", "tags.read", regexp.MustCompile(`\A[a-z]+\z`), regexp.MustCompile(`\A[a-z]+\z`)
	server := serve(t, settings(), newShop().resource(), tag)
	if a := call(t, server, ann("tags.read"), "get", `{"ref":"order"}`); a.Text["ref"] != "tag:order" {
		t.Error(a.Status, a.Body)
	}
}

func TestIncludeDeclarations(t *testing.T) {
	build := func(context.Context, record.DB, caller, order) (any, error) { return nil, nil }
	for want, includes := range map[string][]mcp.Include[caller, order]{
		"needs a Name and Build":          {{Name: "x"}},
		`the include name "ref" is taken`: {{Name: "ref", Build: build}},
		`the include name "x" is taken`:   {{Name: "x", Build: build}, {Name: "x", Build: build}},
	} {
		r := newShop().resource()
		r.Includes = includes
		if _, err := mcp.New(settings(), r); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
}

// Arguments that a schema can't describe are refused when the server starts.
func TestTagDeclarations(t *testing.T) {
	type (
		wide struct {
			N int32 `json:"n" max:"3000000000"`
		}
		listed struct {
			N int `json:"n" enum:"1,2"`
		}
	)
	_, err := mcp.New(settings(),
		mcp.Read[caller, wide]{Tool: "a", Description: "x", Scope: "x", Run: func(context.Context, record.DB, caller, wide) (any, error) { return nil, nil }},
		mcp.Read[caller, listed]{Tool: "b", Description: "x", Scope: "x", Run: func(context.Context, record.DB, caller, listed) (any, error) { return nil, nil }})
	for _, want := range []string{"outside what its type holds", "enum is for strings, not integer"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if text := (&mcp.Error{Code: mcp.Stale, Message: "read it again"}).Error(); !strings.Contains(text, "read it again") {
		t.Error(text)
	}
}

// A deploy would otherwise wait ten seconds for it, and then cut it off.
func TestWaitAtShutdown(t *testing.T) {
	for _, during := range []string{"a pause", "a query", "the worker check", "a failure"} {
		t.Run(during, func(t *testing.T) {
			t.Parallel()
			waitAtShutdown(t, during)
		})
	}
}

func waitAtShutdown(t *testing.T, during string) {
	t.Helper()
	s := newShop()
	waiting := make(chan struct{})
	reached := sync.OnceFunc(func() { close(waiting) })
	// A slow database answers only once it's told to give up.
	stuck := func(ctx context.Context) error { reached(); <-ctx.Done(); return ctx.Err() }
	set := settings()
	var looks atomic.Int64
	set.WorkerRunning = func(ctx context.Context, _ record.DB) (bool, error) {
		if during == "a pause" {
			reached()
		} else if looks.Add(1) == 2 {
			err := stuck(ctx)
			if during == "a failure" {
				err = errors.Join(err, errors.New("the connection broke"))
			}
			return false, err
		}
		return true, nil
	}
	if during == "a query" {
		s.load = func(ctx context.Context) error {
			if looks.Load() == 0 {
				return nil
			}
			return stuck(ctx)
		}
	}
	server := serve(t, set, s.resource())
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	address := make(chan string, 1)
	// #nosec G112 -- Serve supplies the missing timeouts.
	web := &http.Server{Addr: "127.0.0.1:0",
		BaseContext: func(ln net.Listener) context.Context { address <- ln.Addr().String(); return context.Background() },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			server.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), whoKey{}, ann("orders.read"))))
		})}
	served := make(chan error, 1)
	go func() { served <- grailweb.Serve(ctx, web) }()
	go func() { <-waiting; stop() }()
	response, err := http.Post("http://"+<-address, "application/json", //nolint:noctx // The server stops first.
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wait","arguments":{"refs":["order:A1"],"until":["paid"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	if err = errors.Join(err, response.Body.Close(), <-served); err != nil {
		t.Fatal(err)
	}
	if during == "a failure" {
		if text := string(body); strings.Contains(text, "timed_out") || !strings.Contains(text, "Internal error") {
			t.Error("hid a failure behind the timeout", text)
		}
		return
	}
	if text := string(body); !strings.Contains(text, `\"timed_out\":true`) || !strings.Contains(text, `\"order:A1\":\"open\"`) {
		t.Error(text)
	}
}

func TestWaitLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := serve(t, settings(), newShop().resource())
		who := ann("orders.read")
		busy := make(chan bool, 5)
		for range 5 {
			go func() {
				busy <- call(t, server, who, "wait", `{"refs":["order:A1"],"until":["paid"],"timeout_s":9}`).Text["code"] == "busy"
			}()
		}
		refused := 0
		for range 5 {
			if <-busy {
				refused++
			}
		}
		if refused != 1 {
			t.Error(refused, "were refused")
		}
	})
}

func TestSDKClient(t *testing.T) {
	server := serve(t, settings(), newShop().resource())
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "shop.example" // As a proxy on this machine sends it.
		server.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), whoKey{}, ann("orders.read"))))
	}))
	defer web.Close()
	client, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: web.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	list, err := client.ListTools(t.Context(), nil)
	if err != nil || len(list.Tools) != 3 || client.InitializeResult().ProtocolVersion != "2026-07-28" {
		t.Fatal(list, err)
	}
	result, err := client.CallTool(t.Context(), &sdk.CallToolParams{Name: "get", Arguments: map[string]any{"ref": "A1"}})
	if err != nil || result.IsError || !strings.Contains(result.Content[0].(*sdk.TextContent).Text, `"ref":"order:A1"`) {
		t.Fatal(result, err)
	}
}

func BenchmarkCall(b *testing.B) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	server := serve(b, settings(), newShop().resource())
	for b.Loop() {
		call(b, server, ann("orders.read"), "get", `{"ref":"order:A1"}`)
	}
}

type everything struct {
	Text  string           `json:"text,omitempty" min:"2" max:"3"`
	Flag  bool             `json:"flag,omitempty"`
	Small int32            `json:"small,omitempty"`
	Ratio float64          `json:"ratio,omitempty"`
	List  []string         `json:"list,omitempty" enum:"a,b" max:"2"`
	Maybe mcp.Null[string] `json:"maybe,omitzero"`
	Free  mcp.Object       `json:"free,omitempty"`
	Inner *struct {
		N int `json:"n"`
	} `json:"inner,omitempty"`
}

func TestArgumentTypes(t *testing.T) {
	var got everything
	server := serve(t, settings(), mcp.Write[caller, mcp.None, everything]{Tool: "try", Description: "x", Scope: "x", Safety: mcp.Repeatable,
		NoTransaction: func(_ context.Context, _ record.DB, _ caller, _ mcp.None, a everything) (map[string]any, error) {
			got = a
			return nil, nil
		}})
	try := func(args string) answer { got = everything{}; return call(t, server, ann("x"), "try", args) }
	for args, pointer := range map[string]string{
		`{"text":"a"}`: "/text", `{"text":"abcd"}`: "/text", `{"text":1}`: "/text", `{"flag":"yes"}`: "/flag", `{"small":2147483648}`: "/small", `{"ratio":"1"}`: "/ratio", `{"ratio":1e309}`: "/ratio",
		`{"list":["a","c"]}`: "/list/1", `{"list":["a","a","a"]}`: "/list", `{"list":"a"}`: "/list", `{"maybe":1}`: "/maybe", `{"free":[]}`: "/free", `{"inner":{}}`: "/inner", `{"text":null}`: "/text",
	} {
		if a := try(args); a.Text["pointer"] != pointer {
			t.Error(args, a.Body)
		}
	}
	if try(`{}`); got.Maybe.Sent {
		t.Error("an argument that was left out counts as sent")
	}
	if try(`{"maybe":null}`); !got.Maybe.Sent || got.Maybe.Value != nil {
		t.Error("null was lost")
	}
	if try(`{"maybe":"x","free":{"any":[1]},"inner":{"n":4},"ratio":0.5}`); *got.Maybe.Value != "x" || string(got.Free) != `{"any":[1]}` || got.Inner.N != 4 || got.Ratio != 0.5 {
		t.Errorf("%+v", got)
	}
	tools := send(t, server, ann("x"), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Body
	for _, want := range []string{`"type":["string","null"]`, `"minLength":2`, `"additionalProperties":false`, `"idempotentHint":true`} {
		if !strings.Contains(tools, want) {
			t.Error("the list lacks", want, tools)
		}
	}
}

func TestBareKeys(t *testing.T) {
	server := serve(t, settings(), newShop().resource(), refunds())
	who := ann("orders.read", "refunds.read")
	if a := call(t, server, who, "get", `{"ref":"A1"}`); len(a.Text["fix"].([]any)) != 2 || a.Text["pointer"] != "/ref" {
		t.Error(a.Body)
	}
	if a := call(t, server, who, "get", `{"ref":"A9"}`); a.Text["ref"] != "refund:A9" {
		t.Error(a.Body)
	}
	if a := call(t, server, who, "get", `{"ref":"??"}`); a.Text["pointer"] != "/ref" {
		t.Error(a.Body)
	}
	if a := call(t, server, who, "get", `{"ref":"order:A1","include":["x"]}`); a.Text["pointer"] != "/include" {
		t.Error(a.Body)
	}
	if a := call(t, server, who, "wait", `{"refs":["refund:A1"],"until":["paid"]}`); a.Text["pointer"] != "/refs/0" {
		t.Error(a.Body)
	}
}

func TestLongRows(t *testing.T) {
	r := newShop().resource()
	r.Summary = func(order) any {
		return map[string]any{"id": int64(9007199254740993), "note": strings.Repeat("é", 400), "link": "order:A1"}
	}
	a := call(t, serve(t, settings(), r), ann("orders.read"), "find", `{"resource":"order","limit":1}`)
	if !strings.Contains(a.Body, "9007199254740993") {
		t.Error("a large number was rounded:", a.Body)
	}
	row := a.Text["rows"].([]any)[0].(map[string]any)
	if data, _ := json.Marshal(row); len(data) > 300 || row["truncated"].([]any)[0] != "note" || row["link"] != "order:A1" || row["ref"] != "order:A1" {
		t.Error(row)
	}
}
