// Package mcptest calls an application's MCP server as an agent would.
package mcptest

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mbriggs/grail/report"
)

// Agent is a client with one user's access token.
type Agent struct {
	t       testing.TB
	session *sdk.ClientSession
}

// Connect goes through the whole handler, with its check of the token. Get the token from
// oauthtest.Token.
//
//	agent := mcptest.Connect(t, app, "/mcp", token)
//	order := agent.Call("get", map[string]any{"ref": "order:1"})
func Connect(t testing.TB, handler http.Handler, path, token string) *Agent {
	t.Helper()
	return connect(t, handler, path, token, nil)
}

// ConnectPerson is Connect with a client that can ask its person. They read the preview
// of each destructive write, and answer whether to go on.
func ConnectPerson(t testing.TB, handler http.Handler, path, token string, person func(preview string) bool) *Agent {
	t.Helper()
	return connect(t, handler, path, token, person)
}

func connect(t testing.TB, handler http.Handler, path, token string, person func(string) bool) *Agent {
	t.Helper()
	options := &sdk.ClientOptions{}
	if person != nil {
		options.ElicitationHandler = func(_ context.Context, r *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
			if !person(r.Params.Message) {
				return &sdk.ElicitResult{Action: "decline"}, nil
			}
			return &sdk.ElicitResult{Action: "accept", Content: map[string]any{}}, nil
		}
	}
	session, err := sdk.NewClient(&sdk.Implementation{Name: "mcptest", Version: "1"}, options).Connect(t.Context(), &sdk.StreamableClientTransport{
		Endpoint: "http://example.com" + path, HTTPClient: &http.Client{Transport: direct{t, handler, token}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal("mcptest: connect:", err)
	}
	t.Cleanup(func() { _ = session.Close() }) //nolint:errcheck // There is no session to end.
	return &Agent{t: t, session: session}
}

// direct gives requests to a handler without a network.
type direct struct {
	t       testing.TB
	handler http.Handler
	token   string
}

func (d direct) RoundTrip(r *http.Request) (*http.Response, error) {
	in := httptest.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), r.Body)
	in.Header = r.Header.Clone()
	in.Header.Set("Authorization", "Bearer "+d.token)
	w := httptest.NewRecorder()
	if !d.serve(w, in) {
		w = httptest.NewRecorder()
		w.WriteHeader(http.StatusInternalServerError)
	}
	return w.Result(), nil
}

// serve fails the test if a tool panics. Without an answer, closing the session would wait
// for one until the test's time is over, and nobody would see the panic.
func (d direct) serve(w http.ResponseWriter, r *http.Request) (answered bool) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		failure, ok := v.(*report.Panic) // A tool's, with its own stack.
		if !ok {
			failure = &report.Panic{Value: v, Stack: debug.Stack()}
		}
		d.t.Errorf("mcptest: the server panicked: %v", failure)
	}()
	d.handler.ServeHTTP(w, r)
	return true
}

// Answer is what an agent reads. Code is set if the call failed.
type Answer struct {
	Code   string
	Fields map[string]any
	Images int
}

// Call uses a tool. The test ends if the server doesn't answer, or has no such tool for
// this user.
func (a *Agent) Call(tool string, args map[string]any) Answer {
	a.t.Helper()
	result, err := a.session.CallTool(a.t.Context(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		a.t.Fatalf("mcptest: %s: %v", tool, err)
	}
	answer := Answer{Fields: map[string]any{}}
	for _, content := range result.Content {
		switch c := content.(type) {
		case *sdk.TextContent:
			if err := json.Unmarshal([]byte(c.Text), &answer.Fields); err != nil {
				a.t.Fatalf("mcptest: %s: %v", tool, err)
			}
		case *sdk.ImageContent:
			answer.Images++
		}
	}
	if result.IsError {
		answer.Code, _ = answer.Fields["code"].(string)
	}
	return answer
}

func (a *Agent) list() []*sdk.Tool {
	a.t.Helper()
	list, err := a.session.ListTools(a.t.Context(), nil)
	if err != nil {
		a.t.Fatal("mcptest: list the tools:", err)
	}
	slices.SortFunc(list.Tools, func(x, y *sdk.Tool) int { return strings.Compare(x.Name, y.Name) })
	return list.Tools
}

// Tools are the names of the tools that this user has, in order.
func (a *Agent) Tools() []string {
	a.t.Helper()
	names := []string{}
	for _, tool := range a.list() {
		names = append(names, tool.Name)
	}
	return names
}

// Size fails if the tool list takes more bytes than most. An agent reads all of it before
// it starts, so a long one costs its user money and attention.
func (a *Agent) Size(most int) {
	a.t.Helper()
	data, err := json.Marshal(a.list())
	if err != nil {
		a.t.Fatal(err)
	}
	if len(data) > most {
		a.t.Errorf("mcptest: the tool list has %d bytes, over %d", len(data), most)
	}
}

// Docs fails if a Markdown file doesn't list the tools as they are. Run the test with
// UPDATE_MCP_DOCS=1 to write it.
func (a *Agent) Docs(file string) {
	a.t.Helper()
	var b strings.Builder
	b.WriteString("# MCP tools\n\nWritten by a test. Run it with UPDATE_MCP_DOCS=1 after a change.\n")
	for _, tool := range a.list() {
		schema, err := json.Marshal(tool.InputSchema, json.Deterministic(true), jsontext.WithIndent("  "))
		if err != nil {
			a.t.Fatal(err)
		}
		b.WriteString("\n## " + tool.Name + "\n\n" + tool.Description + "\n\n```json\n" + string(schema) + "\n```\n")
	}
	if os.Getenv("UPDATE_MCP_DOCS") == "1" {
		if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil { //nolint:gosec // Documentation for everyone.
			a.t.Fatal(err)
		}
		return
	}
	saved, err := os.ReadFile(file) //nolint:gosec // The test names it.
	if err != nil || string(saved) != b.String() {
		a.t.Errorf("mcptest: %s doesn't list the tools as they are; run this test with UPDATE_MCP_DOCS=1", file)
	}
}
