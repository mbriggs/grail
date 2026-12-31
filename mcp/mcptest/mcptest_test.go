package mcptest_test

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/mcp"
	"github.com/mbriggs/grail/mcp/mcptest"
	"github.com/mbriggs/grail/oauth"
	"github.com/mbriggs/grail/oauth/oauthtest"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

type user struct{ oauth.Access }

func (u user) Actor() string { return u.ClientID + ":" + strconv.FormatInt(u.UserID, 10) }

type none struct{}

func TestAgent(t *testing.T) {
	// An application copies both, and numbers them.
	script, err := fs.ReadFile(mcp.SQLiteMigrations(), "001_create_mcp.sql")
	if err != nil {
		t.Fatal(err)
	}
	table := fstest.MapFS{"002_create_mcp.sql": {Data: script}}
	db := sqlite.Wrap(testdb.SQLite(t, oauth.SQLiteMigrations(), table))
	auth, err := oauth.New(oauth.Settings{DB: db, Issuer: "https://shop.example", Limits: memory.NewCounters(1),
		Resources: []oauth.Resource{{Path: "/mcp", Scopes: []oauth.Scope{{Name: "read", Label: "Read"}, {Name: "write", Label: "Write"}}}},
		Active:    func(context.Context, record.DB, int64) (bool, error) { return true, nil },
		Lock:      func(context.Context, record.Tx, int64) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	picture := []byte("a picture")
	server, err := mcp.New(mcp.Settings[user]{Name: "shop", Key: bytes.Repeat([]byte("k"), 32), DB: db, Forbid: oauth.Forbid,
		Caller: func(ctx context.Context) (user, error) { a, _ := oauth.Current(ctx); return user{a}, nil }},
		mcp.Read[user, none]{Tool: "look", Description: "Look", Scope: "read", Run: func(_ context.Context, _ record.DB, u user, _ none) (any, error) {
			return mcp.WithImages(map[string]any{"user": u.UserID}, mcp.Image{Type: "image/webp", Data: picture}), nil
		}},
		mcp.Write[user, mcp.None, none]{Tool: "reset", Description: "Reset", Scope: "write", Safety: mcp.Destructive,
			Preview: func(context.Context, record.DB, user, mcp.None, none) (mcp.Preview, error) {
				return mcp.Preview{Summary: "Reset?"}, nil
			},
			Run: func(context.Context, record.Tx, user, mcp.None, none) (map[string]any, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	handler := auth.Protect("/mcp", server)
	token := oauthtest.Token(t, auth, db, "/mcp", 7, "read", "write")
	agent := mcptest.Connect(t, handler, "/mcp", token)
	if tools := agent.Tools(); !slices.Equal(tools, []string{"look", "reset"}) {
		t.Fatal(tools)
	}
	if a := agent.Call("look", nil); a.Fields["user"] != 7.0 || a.Images != 1 || a.Code != "" {
		t.Fatal(a)
	}
	if a := agent.Call("reset", nil); a.Code != "forbidden" {
		t.Fatal(a)
	}
	agree := false
	asked := ""
	person := mcptest.ConnectPerson(t, handler, "/mcp", token, func(preview string) bool { asked = preview; return agree })
	if a := person.Call("reset", nil); a.Code != "declined" || asked != "Reset?" {
		t.Fatal(a, asked)
	}
	agree = true
	if a := person.Call("reset", nil); a.Fields["outcome"] != "changed" {
		t.Fatal(a)
	}
	reader := mcptest.Connect(t, handler, "/mcp", oauthtest.Token(t, auth, db, "/mcp", 7, "read"))
	if tools := reader.Tools(); !slices.Equal(tools, []string{"look"}) {
		t.Fatal(tools)
	}

	file := filepath.Join(t.TempDir(), "mcp.md")
	watch := &quiet{TB: t}
	failing := mcptest.Connect(watch, handler, "/mcp", token)
	failing.Docs(file)
	failing.Size(10)
	if watch.failures != 2 {
		t.Error("Docs and Size found", watch.failures, "problems")
	}
	t.Setenv("UPDATE_MCP_DOCS", "1")
	agent.Docs(file)
	t.Setenv("UPDATE_MCP_DOCS", "")
	agent.Docs(file)
	agent.Size(10_000)
	if text, err := os.ReadFile(file); err != nil || //nolint:gosec // This test wrote it.
		!strings.Contains(string(text), "## reset") {
		t.Error(string(text), err)
	}
	picture = make([]byte, 5<<20)
	if _, err := reader.TryCall("look"); err == nil {
		t.Error("a huge image went out")
	}
}

// The clean-up of a real test closes the session, which waits for every answer.
func TestServerPanic(t *testing.T) {
	watch := &quiet{TB: t}
	server, err := mcp.New(mcp.Settings[user]{Name: "shop", Key: bytes.Repeat([]byte("k"), 32),
		DB:     sqlite.Wrap(testdb.SQLite(t)),
		Forbid: func(http.ResponseWriter, *http.Request, ...string) bool { return false },
		Caller: func(context.Context) (user, error) { return user{oauth.Access{Scopes: []string{"read"}}}, nil }},
		mcp.Read[user, none]{Tool: "look", Description: "Looks.", Scope: "read", Run: brokenTool})
	if err != nil {
		t.Fatal(err)
	}
	agent := mcptest.Connect(watch, server, "/mcp", "")
	if _, err := agent.TryCall("look"); err == nil || watch.failures != 1 {
		t.Error(err, watch.failures)
	}
	if !strings.Contains(watch.last, "broken") || !strings.Contains(watch.last, "brokenTool") {
		t.Error("the failure doesn't say what broke, and where:", watch.last)
	}
}

func brokenTool(context.Context, record.DB, user, none) (any, error) { panic("broken") }

// quiet counts failures instead of having them.
type quiet struct {
	testing.TB
	failures int
	last     string
}

func (q *quiet) Errorf(format string, args ...any) {
	q.failures++
	q.last = fmt.Sprintf(format, args...)
}
