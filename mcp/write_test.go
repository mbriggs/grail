package mcp_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	_ "modernc.org/sqlite"

	internaldb "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/mcp"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/testdb"
)

var items = fstest.MapFS{"002_items.sql": {Data: []byte(`CREATE TABLE items (id bigint PRIMARY KEY, owner text NOT NULL, name text NOT NULL, state text NOT NULL, attempt bigint NOT NULL);
INSERT INTO items VALUES (1, 'ann', 'first', 'open', 1), (2, 'bob', 'second', 'open', 1);
---- create above / drop below ----
DROP TABLE items;`)}}

type item struct {
	ID                 int64
	Owner, Name, State string
	Attempt            int64
}

type (
	noArgs struct{}
	rename struct {
		Name string `json:"name" max:"20"`
	}
)

// store is an application whose writes a test can change.
type store struct {
	db       record.DB
	server   *mcp.Server[caller]
	runs     atomic.Int64
	prepare  func(ctx context.Context, request string) error
	undone   atomic.Int64
	refused  string
	lost     error // What a read fails with once a write ran.
	finish   func() error
	mu       sync.Mutex
	at       time.Time
	reported atomic.Int64
}

func (s *store) now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.at
}

func (s *store) pass(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.at = s.at.Add(d)
}

func (s *store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.server.ServeHTTP(w, r.WithContext(report.WithSubscriber(report.Scope(r.Context()), "test", func(context.Context, report.Event) { s.reported.Add(1) })))
}

func find(ctx context.Context, db record.DB, who caller, key string) (item, error) {
	i := item{}
	id, ok := mcp.ParseID(key)
	if key == "top" {
		// This key can name another record later.
		if err := record.ScanRow(ctx, db, `SELECT max(id) FROM items WHERE owner=$1`, []any{who.name}, &id); err != nil {
			return i, err
		}
	} else if !ok {
		return i, sql.ErrNoRows
	}
	err := record.ScanRow(ctx, db, `SELECT id,owner,name,state,attempt FROM items WHERE id=$1 AND owner=$2`, []any{id, who.name}, &i.ID, &i.Owner, &i.Name, &i.State, &i.Attempt)
	return i, err
}

func hold(ctx context.Context, tx record.Tx, _ caller, i item) error {
	_, err := tx.Exec(ctx, `UPDATE items SET id=id WHERE id=$1`, i.ID)
	return err
}

func (s *store) set(ctx context.Context, tx record.Tx, i item, column, value string) (map[string]any, error) {
	s.runs.Add(1)
	_, err := tx.Exec(ctx, `UPDATE items SET `+column+`=$1 WHERE id=$2`, value, i.ID)
	if err == nil && s.finish != nil {
		err = s.finish()
	}
	return map[string]any{"run": s.runs.Load()}, err
}

func open(t *testing.T, db record.DB, change func(*mcp.Settings[caller])) *store {
	s := &store{db: db, at: time.Now()}
	set := settings()
	set.DB, set.Now = db, s.now
	if change != nil {
		change(&set)
	}
	write := func(w mcp.Write[caller, item, rename]) mcp.Write[caller, item, rename] {
		w.Description, w.Scope = "Changes an item", "items.write"
		return w
	}
	s.server = serve(t, set, mcp.Resource[caller, item, noArgs]{
		About: mcp.About{Kind: "item", Description: "An item", Key: "its id", Shape: regexp.MustCompile(`\A([0-9]+|top)\z`)}, Scope: "items.read",
		Load: func(ctx context.Context, db record.DB, who caller, key string) (item, error) {
			if s.lost != nil && s.runs.Load() > 0 {
				return item{}, s.lost
			}
			return find(ctx, db, who, key)
		},
		KeyOf: func(i item) string { return mcp.IDRef("", i.ID)[1:] }, State: func(i item) string { return i.State },
		Summary: func(i item) any { return map[string]any{"name": i.Name} },
		Fields: func(_ context.Context, _ record.DB, _ caller, i item) (any, error) {
			return map[string]any{"name": i.Name}, nil
		},
		Writes: []mcp.Action[caller, item]{
			write(mcp.Write[caller, item, rename]{Tool: "rename", Safety: mcp.Once, Lock: hold,
				Refused: func(context.Context, record.DB, caller, item) (string, error) { return s.refused, nil },
				Run: func(ctx context.Context, tx record.Tx, _ caller, i item, a rename) (map[string]any, error) {
					return s.set(ctx, tx, i, "name", a.Name)
				}}),
			write(mcp.Write[caller, item, rename]{Tool: "label", Safety: mcp.Repeatable, Args: func(i item) map[string]any { return map[string]any{"name": i.Name} },
				NoTransaction: func(ctx context.Context, db record.DB, _ caller, i item, a rename) (map[string]any, error) {
					_, err := db.Exec(ctx, `UPDATE items SET name=$1 WHERE id=$2`, a.Name, i.ID)
					return nil, err
				}}),
			write(mcp.Write[caller, item, rename]{Tool: "retry", Safety: mcp.Expects, Lock: hold, Attempt: func(i item) int64 { return i.Attempt },
				Run: func(ctx context.Context, tx record.Tx, _ caller, i item, a rename) (map[string]any, error) {
					return s.set(ctx, tx, i, "name", a.Name)
				}}),
			write(mcp.Write[caller, item, rename]{Tool: "convert", Safety: mcp.Once, Lock: hold, ClaimFor: 10 * time.Minute,
				Prepare: func(ctx context.Context, _ record.DB, _ caller, i item, a rename, request string) (mcp.Prepared, error) {
					var err error
					if s.prepare != nil {
						err = s.prepare(ctx, request)
					}
					return mcp.Prepared{
						Run: func(ctx context.Context, tx record.Tx) (map[string]any, error) {
							return s.set(ctx, tx, i, "name", a.Name)
						},
						Undo: func(ctx context.Context) error { s.undone.Add(1); return ctx.Err() },
					}, err
				}}),
			mcp.Write[caller, item, noArgs]{Tool: "close", Description: "Closes an item", Scope: "items.write", Safety: mcp.Destructive, Lock: hold,
				Refuse: func(who caller) string {
					if who.name == "guest" {
						return "close is for staff"
					}
					return ""
				},
				Preview: func(_ context.Context, _ record.DB, _ caller, i item, _ noArgs) (mcp.Preview, error) {
					return mcp.Preview{Summary: "Close " + i.Name + "?", Counts: map[string]any{"open_orders": 2}, Irreversible: []string{"It can't be opened again."}}, nil
				},
				Run: func(ctx context.Context, tx record.Tx, _ caller, i item, _ noArgs) (map[string]any, error) {
					return s.set(ctx, tx, i, "state", "closed")
				}},
		},
		Offers: []mcp.Offer[item]{{Tool: "add", Args: func(i item) map[string]any { return map[string]any{"name": i.Name + " copy"} }}},
	}, mcp.Write[caller, mcp.None, rename]{Tool: "add", Description: "Adds an item", Scope: "items.write", Safety: mcp.Once,
		Run: func(ctx context.Context, tx record.Tx, who caller, _ mcp.None, a rename) (map[string]any, error) {
			_, err := tx.Exec(ctx, `INSERT INTO items SELECT max(id)+1, $1, $2, 'open', 1 FROM items`, who.name, a.Name)
			return map[string]any{"added": a.Name}, err
		}})
	return s
}

// trusting lets agents confirm destructive writes.
func trusting(set *mcp.Settings[caller]) { set.AllowAgentConfirm = true }

func both(t *testing.T, change func(*mcp.Settings[caller]), run func(*testing.T, *store)) {
	t.Helper()
	t.Run("postgres", func(t *testing.T) {
		run(t, open(t, pgdb.Wrap(internaldb.Postgres(t, items, mcp.Migrations())), change))
	})
	t.Run("sqlite", func(t *testing.T) {
		run(t, open(t, sqlite.Wrap(testdb.SQLite(t, items, mcp.SQLiteMigrations())), change))
	})
}

var editor = ann("items.read", "items.write")

const (
	id1 = `"request_id":"0b4f1a52-6d3c-4b8a-9f1e-2c7d8e9f0a1b"`
	id2 = `"request_id":"1b4f1a52-6d3c-4b8a-9f1e-2c7d8e9f0a1b"`
)

func (s *store) name(t *testing.T, id int64) string {
	t.Helper()
	var name string
	if err := record.ScanRow(t.Context(), s.db, `SELECT name FROM items WHERE id=$1`, []any{id}, &name); err != nil {
		t.Fatal(err)
	}
	return name
}

func (s *store) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := s.db.Exec(t.Context(), query); err != nil {
		t.Fatal(err)
	}
}

func TestOnce(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		args := `{"item":"item:1","name":"new",` + id1 + `}`
		first := call(t, s, editor, "rename", args)
		if first.Text["outcome"] != "changed" || first.Text["ref"] != "item:1" || s.name(t, 1) != "new" {
			t.Fatal(first.Body)
		}
		if again := call(t, s, editor, "rename", args); again.Text["replayed"] != true || again.Text["run"] != 1.0 || s.runs.Load() != 1 {
			t.Fatal(again.Body)
		}
		if other := call(t, s, editor, "rename", `{"item":"item:1","name":"x",`+id1+`}`); other.Text["pointer"] != "/request_id" {
			t.Fatal(other.Body)
		}
		// Someone who can't see the record any more learns nothing about it.
		s.exec(t, `UPDATE items SET owner='bob' WHERE id=1`)
		if lost := call(t, s, editor, "rename", args); lost.Text["outcome"] != "done" || lost.Text["ref"] != nil || lost.Text["run"] != nil {
			t.Fatal(lost.Body)
		}
		// A rule that only the database knows is asked again, and a failure uses up no ID.
		s.exec(t, `UPDATE items SET owner='ann' WHERE id=1`)
		s.refused = "not today"
		if no := call(t, s, editor, "rename", `{"item":"1","name":"y",`+id2+`}`); no.Text["code"] != "guard_failed" || s.name(t, 1) != "new" {
			t.Fatal(no.Body)
		}
		s.refused = ""
		if yes := call(t, s, editor, "rename", `{"item":"1","name":"y",`+id2+`}`); yes.Text["outcome"] != "changed" {
			t.Fatal(yes.Body)
		}
	})
}

func TestTogether(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		for _, tool := range []string{"rename", "convert"} {
			s.runs.Store(0)
			id := map[string]string{"rename": id1, "convert": id2}[tool]
			var group sync.WaitGroup
			var changed, later atomic.Int64
			for range 8 {
				group.Go(func() {
					a := call(t, s, editor, tool, `{"item":"item:1","name":"`+tool+`",`+id+`}`)
					switch {
					case a.Text["outcome"] == "changed":
						changed.Add(1)
					case a.Text["code"] == "conflict" && a.Text["retryable"] == true:
						later.Add(1)
					default:
						t.Error(tool, a.Body)
					}
				})
			}
			group.Wait()
			if s.runs.Load() != 1 || changed.Load() == 0 || tool == "rename" && later.Load() != 0 {
				t.Error(tool, s.runs.Load(), changed.Load(), later.Load())
			}
		}
	})
}

func TestPrepare(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		args := `{"item":"item:1","name":"new",` + id1 + `}`
		// A failure undoes the slow work, and the same request can be made again.
		s.prepare = func(context.Context, string) error { return errors.New("no space") }
		if a := call(t, s, editor, "convert", args); a.Error == nil || s.undone.Load() != 1 {
			t.Fatal(a.Body, s.undone.Load())
		}
		s.prepare, s.finish = nil, func() error { return errors.New("broken") }
		if a := call(t, s, editor, "convert", args); a.Error == nil || s.undone.Load() != 2 || s.name(t, 1) != "first" {
			t.Fatal(a.Body, s.undone.Load())
		}
		s.finish = nil
		// This one outlasts its claim, and a second copy finishes first.
		s.runs.Store(0)
		started := false
		s.prepare = func(_ context.Context, request string) error {
			if !strings.Contains(id1, request) {
				t.Error("Prepare got", request)
			}
			if started {
				return nil
			}
			started = true
			if a := call(t, s, editor, "convert", args); a.Text["code"] != "conflict" { //nolint:contextcheck // Another call, made meanwhile.
				t.Error("a copy started too early:", a.Body)
			}
			if a := call(t, s, editor, "convert", `{"item":"item:1","name":"x",`+id1+`}`); a.Text["code"] != "invalid_params" { //nolint:contextcheck // The same.
				t.Error(a.Body)
			}
			s.pass(11 * time.Minute)
			if a := call(t, s, editor, "convert", args); a.Text["outcome"] != "changed" { //nolint:contextcheck // The same.
				t.Error("the copy failed:", a.Body)
			}
			return nil
		}
		if a := call(t, s, editor, "convert", args); a.Text["code"] != "conflict" || s.undone.Load() != 3 || s.runs.Load() != 1 {
			t.Fatal(a.Body, s.undone.Load(), s.runs.Load())
		}
		if a := call(t, s, editor, "convert", args); a.Text["replayed"] != true {
			t.Fatal("the late call took the answer away:", a.Body)
		}
	})
}

func TestClientLeaves(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		ctx, leave := context.WithCancel(context.WithValue(t.Context(), whoKey{}, editor))
		s.prepare = func(ctx context.Context, _ string) error { leave(); return ctx.Err() }
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"convert","arguments":{"item":"1","name":"new",`+id1+`}}}`))
		r.Header.Set("Content-Type", "application/json")
		s.ServeHTTP(httptest.NewRecorder(), r)
		if a := call(t, s, editor, "convert", `{"item":"1","name":"new",`+id1+`}`); a.Text["replayed"] != true || s.name(t, 1) != "new" {
			t.Fatal(a.Body)
		}
	})
}

func TestOtherWrites(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		if a := call(t, s, editor, "retry", `{"item":"1","name":"new","expect":{"attempt_id":2}}`); a.Text["code"] != "stale" {
			t.Error(a.Body)
		}
		if a := call(t, s, editor, "retry", `{"item":"1","name":"new","expect":{"attempt_id":1}}`); a.Text["outcome"] != "changed" {
			t.Error(a.Body)
		}
		if a := call(t, s, editor, "label", `{"item":"1","name":"new"}`); a.Text["outcome"] != "unchanged" {
			t.Error(a.Body)
		}
		for args, pointer := range map[string]string{`{"item":"order:1","name":"x"}`: "/item", `{"item":"item:","name":"x"}`: "/item", `{"item":"item:x","name":"x"}`: "/item", `{"item":"1"}`: "/"} {
			if a := call(t, s, editor, "label", args); a.Text["pointer"] != pointer {
				t.Error(args, a.Body)
			}
		}
		if a := call(t, s, editor, "add", `{"name":"third",`+id1+`}`); a.Text["added"] != "third" || s.name(t, 3) != "third" {
			t.Error(a.Body)
		}
		got := call(t, s, editor, "get", `{"ref":"item:1"}`).Text["actions"].([]any)
		seen := map[string]map[string]any{}
		for _, action := range got {
			seen[action.(map[string]any)["tool"].(string)] = action.(map[string]any)
		}
		if len(seen) != 6 || seen["rename"]["args"].(map[string]any)["request_id"] == nil || seen["rename"]["needs"].([]any)[0] != "name" || seen["label"]["ready"] != true ||
			seen["add"]["args"].(map[string]any)["name"] != "new copy" {
			t.Error(got)
		}
	})
}

func TestWriteScopes(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		reader := ann("items.read")
		if a := call(t, s, reader, "rename", `{}`); a.Status != http.StatusForbidden || a.Body != "needs items.write" {
			t.Error(a.Status, a.Body)
		}
		if a := call(t, s, ann("items.write"), "rename", `{}`); a.Status != http.StatusForbidden || a.Body != "needs items.read" {
			t.Error(a.Status, a.Body)
		}
		guest := caller{"guest", editor.scopes}
		if a := call(t, s, guest, "close", `{"item":"1"}`); a.Text["message"] != "close is for staff" {
			t.Error(a.Body)
		}
		// Allowing the scope wouldn't help them, so they aren't asked to.
		if a := call(t, s, caller{"guest", []string{"items.read"}}, "close", `{"item":"1"}`); a.Text["message"] != "close is for staff" {
			t.Error(a.Status, a.Body)
		}
		if a := call(t, s, ann(), "rename", `{}`); a.Body != "needs items.read items.write" {
			t.Error("didn't ask for both scopes at once:", a.Body)
		}
		for _, action := range call(t, s, reader, "get", `{"ref":"item:1"}`).Text["actions"].([]any) {
			if a := action.(map[string]any); a["ready"] != false || !strings.Contains(a["blocked_reason"].(string), "items.write") {
				t.Error(a)
			} else if a["args"].(map[string]any)["name"] != nil {
				t.Error("filled in a call that they can't make", a)
			}
		}
	})
}

func TestToken(t *testing.T) {
	both(t, trusting, func(t *testing.T, s *store) {
		preview := call(t, s, editor, "close", `{"item":"item:1"}`)
		token, _ := preview.Text["confirm"].(string)
		if token == "" || preview.Text["preview"].(map[string]any)["summary"] != "Close first?" {
			t.Fatal(preview.Body)
		}
		confirm := `{"item":"item:1","confirm":"` + token + `"}`
		for name, a := range map[string]answer{
			"another caller": call(t, s, caller{"bob", editor.scopes}, "close", confirm),
			"another record": call(t, s, editor, "close", `{"item":"item:2","confirm":"`+token+`"}`),
			"made up":        call(t, s, editor, "close", `{"item":"item:1","confirm":"x"}`),
		} {
			if a.Text["code"] != "confirm_required" {
				t.Error(name, a.Body)
			}
		}
		s.exec(t, `UPDATE items SET name='renamed' WHERE id=1`)
		moved := call(t, s, editor, "close", confirm)
		if moved.Text["code"] != "preview_changed" || s.runs.Load() != 0 {
			t.Fatal(moved.Body)
		}
		confirm = `{"item":"item:1","confirm":"` + moved.Text["confirm"].(string) + `"}`
		if done := call(t, s, editor, "close", confirm); done.Text["state"] != "closed" {
			t.Fatal(done.Body)
		}
		if again := call(t, s, editor, "close", confirm); again.Text["replayed"] != true || s.runs.Load() != 1 {
			t.Fatal(again.Body)
		}
		old := call(t, s, editor, "close", `{"item":"item:1"}`).Text["confirm"].(string)
		s.pass(31 * time.Minute)
		if late := call(t, s, editor, "close", `{"item":"item:1","confirm":"`+old+`"}`); late.Text["code"] != "confirm_required" {
			t.Fatal(late.Body)
		}
		// One that was used gives its answer for as long as that is kept.
		if again := call(t, s, editor, "close", confirm); again.Text["replayed"] != true || s.runs.Load() != 1 {
			t.Fatal(again.Body)
		}
		s.pass(48 * time.Hour)
		if gone := call(t, s, editor, "close", confirm); gone.Text["code"] != "confirm_required" || s.runs.Load() != 1 {
			t.Fatal(gone.Body)
		}
	})
}

func TestPerson(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		if a := call(t, s, editor, "close", `{"item":"item:1"}`); a.Text["code"] != "forbidden" || !strings.Contains(a.Body, "form elicitation") {
			t.Fatal(a.Body)
		}
		// An agent isn't told of a token that it can't use, and can't send one.
		if a := call(t, s, editor, "close", `{"item":"item:1","confirm":"x"}`); a.Text["code"] != "invalid_params" || s.runs.Load() != 0 {
			t.Fatal(a.Body)
		}
		web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), whoKey{}, editor)))
		}))
		defer web.Close()
		asked := ""
		person := func(answer string, before func()) *sdk.CallToolResult {
			t.Helper()
			client, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, &sdk.ClientOptions{ElicitationHandler: func(_ context.Context, r *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
				asked = r.Params.Message
				if before != nil {
					before()
					before = nil
				}
				return &sdk.ElicitResult{Action: answer, Content: map[string]any{}}, nil
			}}).Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: web.URL}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Close() }()
			result, err := client.CallTool(t.Context(), &sdk.CallToolParams{Name: "close", Arguments: map[string]any{"item": "item:1"}})
			if err != nil {
				t.Fatal(err)
			}
			return result
		}
		for _, answer := range []string{"decline", "cancel"} {
			if r := person(answer, nil); !r.IsError || !strings.Contains(r.Content[0].(*sdk.TextContent).Text, `"code":"declined"`) || s.runs.Load() != 0 {
				t.Fatal(answer, r)
			}
		}
		if asked != "Close first?\nopen orders: 2\nThis can't be undone:\n- It can't be opened again." {
			t.Fatal(asked)
		}
		// What they agreed to changed meanwhile, so they are asked again.
		if r := person("accept", func() { s.exec(t, `UPDATE items SET name='renamed' WHERE id=1`) }); r.IsError || !strings.HasPrefix(asked, "What this would change has moved since you were asked, so please read it again.\nClose renamed?") || s.runs.Load() != 1 {
			t.Fatal(r, asked)
		}
	})
}

func TestPersonState(t *testing.T) {
	both(t, trusting, func(t *testing.T, s *store) {
		can := `{"elicitation":{"form":{}}}`
		ask := func(extra string) answer {
			return send(t, s, editor, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"close","arguments":{"item":"item:1"},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",
				"io.modelcontextprotocol/clientInfo":{"name":"x","version":"1"},"io.modelcontextprotocol/clientCapabilities":`+can+`}`+extra+`}}`,
				"Mcp-Protocol-Version", "2026-07-28", "Mcp-Method", "tools/call", "Mcp-Name", "close")
		}
		first := ask("")
		state := regexp.MustCompile(`"requestState":"([^"]+)"`).FindStringSubmatch(first.Body)
		if state == nil {
			t.Fatal(first.Body)
		}
		// An agent that saw the state can't confirm with it, and silence isn't consent.
		if a := call(t, s, editor, "close", `{"item":"item:1","confirm":"`+state[1]+`"}`); a.Text["code"] != "confirm_required" {
			t.Fatal(a.Body)
		}
		if a := ask(`,"requestState":"` + state[1] + `"`); a.Text["code"] != "invalid_params" || s.runs.Load() != 0 {
			t.Fatal(a.Body)
		}
		// If something moved, the person is asked again, and the agent gets nothing that it
		// could confirm by itself.
		s.exec(t, `UPDATE items SET name='renamed' WHERE id=1`)
		can = `{}`
		again := ask(`,"requestState":"` + state[1] + `","inputResponses":{"confirm":{"action":"accept","content":{}}}`)
		if !strings.Contains(again.Body, `"requestState"`) || !strings.Contains(again.Body, "has moved since you were asked") || strings.Contains(again.Body, `"expires_at"`) || s.runs.Load() != 0 {
			t.Fatal(again.Body)
		}
	})
}

func TestSweep(t *testing.T) {
	both(t, func(set *mcp.Settings[caller]) {}, func(t *testing.T, s *store) {
		s.pass(-49 * time.Hour)
		call(t, s, editor, "add", `{"name":"old",`+id1+`}`)
		s.pass(49 * time.Hour)
		call(t, s, editor, "add", `{"name":"new",`+id2+`}`)
		if n, more, err := mcp.Sweep(s.db)(t.Context()); n != 1 || more || err != nil {
			t.Fatal(n, more, err)
		}
	})
}

// A call can take over an old claim while Sweep waits for its row.
func TestSweepRenewed(t *testing.T) {
	db := pgdb.Wrap(internaldb.Postgres(t, items, mcp.Migrations()))
	if _, err := db.Exec(t.Context(), `INSERT INTO grail_mcp.requests (actor,kind,request_id,tool,args,holder,held_until,created_at) VALUES ('ann','once','x','convert','x','first',1,1)`); err != nil {
		t.Fatal(err)
	}
	swept := make(chan error, 1)
	err := db.Transaction(t.Context(), func(tx record.Tx) error {
		if _, err := tx.Exec(t.Context(), `UPDATE grail_mcp.requests SET holder='second', held_until=$1`, time.Now().Add(time.Hour).Unix()); err != nil {
			return err
		}
		go func() {
			_, _, err := mcp.Sweep(db)(t.Context())
			swept <- err
		}()
		for {
			var waiting bool
			err := record.ScanRow(t.Context(), db, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE 'DELETE FROM grail_mcp%')`, nil, &waiting)
			if err != nil || waiting {
				return err
			}
			time.Sleep(time.Millisecond)
		}
	})
	if err = errors.Join(err, <-swept); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := record.ScanRow(t.Context(), db, `SELECT count(*) FROM grail_mcp.requests`, nil, &left); err != nil || left != 1 {
		t.Fatal("deleted a claim that was renewed", left, err)
	}
}

// Only a record that is certainly gone was removed by the write.
func TestUnreadableAfterwards(t *testing.T) {
	both(t, nil, func(t *testing.T, s *store) {
		s.lost = errors.Join(&mcp.Error{Code: mcp.NotFound, Message: "gone"}, errors.New("the disk failed"))
		if a := call(t, s, editor, "rename", `{"item":"item:1","name":"new",`+id1+`}`); a.Text["outcome"] != nil || s.reported.Load() != 1 {
			t.Fatal(a.Body, s.reported.Load())
		}
		if s.name(t, 1) != "first" {
			t.Fatal("kept a change that it reported as failed")
		}
	})
}

func TestWriteLogs(t *testing.T) {
	var logs bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(before)
	both(t, nil, func(t *testing.T, s *store) {
		logs.Reset()
		call(t, s, editor, "label", `{"item":"1","name":"private"}`)
		if out := logs.String(); strings.Contains(out, "private") || !strings.Contains(out, "changed=[name]") || !strings.Contains(out, "state_before=open") {
			t.Fatal(out)
		}
	})
}

func TestWriteDeclarations(t *testing.T) {
	run := func(context.Context, record.Tx, caller, mcp.None, noArgs) (map[string]any, error) { return nil, nil }
	good := mcp.Write[caller, mcp.None, noArgs]{Tool: "x", Description: "x", Scope: "x", Safety: mcp.Once, Run: run}
	for want, change := range map[string]func(*mcp.Write[caller, mcp.None, noArgs]){
		"needs a Tool":          func(w *mcp.Write[caller, mcp.None, noArgs]) { w.Scope = "" },
		"needs a Safety":        func(w *mcp.Write[caller, mcp.None, noArgs]) { w.Safety = "" },
		"needs one of Run":      func(w *mcp.Write[caller, mcp.None, noArgs]) { w.Run = nil },
		"needs a Preview":       func(w *mcp.Write[caller, mcp.None, noArgs]) { w.Safety = mcp.Destructive },
		"needs an Attempt":      func(w *mcp.Write[caller, mcp.None, noArgs]) { w.Safety = mcp.Expects },
		`two tools named "get"`: func(w *mcp.Write[caller, mcp.None, noArgs]) { w.Tool = "get" },
	} {
		w := good
		change(&w)
		if _, err := mcp.New(settings(), w); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	type clash struct {
		Confirm string `json:"request_id"`
	}
	for _, safety := range []mcp.Safety{mcp.Once, mcp.Repeatable} {
		_, err := mcp.New(settings(), mcp.Write[caller, mcp.None, clash]{Tool: "x", Description: "x", Scope: "x", Safety: safety,
			Run: func(context.Context, record.Tx, caller, mcp.None, clash) (map[string]any, error) { return nil, nil }})
		if err == nil || !strings.Contains(err.Error(), "a name that mcp adds") {
			t.Error(safety, err)
		}
	}
}

func TestMovingKey(t *testing.T) {
	both(t, trusting, func(t *testing.T, s *store) {
		args := `{"item":"item:top","name":"new",` + id1 + `}`
		if a := call(t, s, editor, "rename", args); a.Text["ref"] != "item:1" {
			t.Fatal(a.Body)
		}
		token := call(t, s, editor, "close", `{"item":"item:top"}`).Text["confirm"].(string)
		s.exec(t, `INSERT INTO items VALUES (5, 'ann', 'new', 'open', 1)`)
		if a := call(t, s, editor, "rename", args); a.Text["outcome"] != "done" || a.Text["ref"] != nil {
			t.Fatal(a.Body)
		}
		if a := call(t, s, editor, "close", `{"item":"item:top","confirm":"`+token+`"}`); a.Text["code"] != "confirm_required" || !strings.Contains(a.Body, "names another record now") {
			t.Fatal(a.Body)
		}
	})
}

// Each mistake in a resource is named when the server starts.
func TestResourceDeclarations(t *testing.T) {
	type (
		channel struct {
			C chan int `json:"c"`
		}
		plain = mcp.Resource[caller, item, noArgs]
	)
	good := plain{
		About: mcp.About{Kind: "item", Description: "An item", Key: "its id", Shape: regexp.MustCompile(`\A[0-9]+\z`), Sorts: []string{"id"}}, Scope: "items.read",
		Load: find, KeyOf: func(item) string { return "1" }, Summary: func(item) any { return nil },
		Fields: func(context.Context, record.DB, caller, item) (any, error) { return nil, nil },
		List:   func(context.Context, record.DB, caller, noArgs, mcp.Page) ([]item, int64, error) { return nil, 0, nil },
	}
	offers := good
	offers.Writes = []mcp.Action[caller, item]{mcp.Write[caller, item, noArgs]{Tool: "x", Description: "x", Scope: "x", Safety: mcp.Repeatable,
		Run: func(context.Context, record.Tx, caller, item, noArgs) (map[string]any, error) { return nil, nil }}}
	offers.Offers = []mcp.Offer[item]{{Tool: "x"}}
	broken := good
	broken.Writes = []mcp.Action[caller, item]{mcp.Write[caller, item, noArgs]{Tool: "x"}}
	for want, part := range map[string][]mcp.Part[caller]{
		`resource "item" is there twice`: {good, good},
		`resource "item": `:              {broken},
		`offers "x", which isn't`:        {offers},
		`resource "badge": `: {mcp.Resource[caller, item, channel]{
			About: mcp.About{Kind: "badge", Description: "A badge", Key: "its id", Shape: good.Shape, Sorts: good.Sorts}, Scope: good.Scope,
			Load: good.Load, KeyOf: good.KeyOf, Summary: good.Summary, Fields: good.Fields,
			List: func(context.Context, record.DB, caller, channel, mcp.Page) ([]item, int64, error) { return nil, 0, nil },
		}},
		"its filters must be a struct": {mcp.Resource[caller, item, string]{
			About: good.About, Scope: good.Scope, Load: good.Load, KeyOf: good.KeyOf, Summary: good.Summary, Fields: good.Fields,
			List: func(context.Context, record.DB, caller, string, mcp.Page) ([]item, int64, error) { return nil, 0, nil },
		}},
	} {
		if _, err := mcp.New(settings(), part...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
}
