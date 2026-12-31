package mcp

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mbriggs/grail/report"
)

// message is what the server reads of a request before the SDK does. Its names are
// exact and can't repeat, so both read the same call.
type message struct {
	Version string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id"`
	Method  string         `json:"method"`
	Params  struct {
		Name      string         `json:"name"`
		Arguments jsontext.Value `json:"arguments"`
		Rest      jsontext.Value `json:",embed"`
	} `json:"params"`
	Rest jsontext.Value `json:",embed"`
}

// ServeHTTP answers one message. It opens no stream and keeps no session.
func (s *Server[C]) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !acceptable(w, r) {
		return
	}
	who, err := s.settings.Caller(r.Context())
	if err == nil && who.Actor() == "" {
		err = errors.New("mcp: the caller has no Actor")
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	m, ok := s.receive(w, r)
	if !ok {
		return
	}
	// The web server's own limit is for ordinary pages. A wait takes longer.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(s.timeFor(m) + 5*time.Second)) //nolint:errcheck // A test's writer has none.
	if scopes := s.lacks(who, m); len(scopes) > 0 && s.settings.Forbid != nil && s.settings.Forbid(w, r, scopes...) {
		return
	}
	s.serve(w, r, who, m)
}

func refuse(w http.ResponseWriter, status int, why string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, map[string]string{"error": why}) //nolint:errcheck // The client may have gone.
}

func (s *Server[C]) fail(w http.ResponseWriter, r *http.Request, err error) {
	report.Send(r.Context(), err, report.Options{Unhandled: true, Source: "mcp"})
	refuse(w, http.StatusInternalServerError, "Something went wrong.")
}

func acceptable(w http.ResponseWriter, r *http.Request) bool {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch {
	case r.Method != http.MethodPost:
		w.Header().Set("Allow", http.MethodPost)
		refuse(w, http.StatusMethodNotAllowed, "POST one JSON-RPC message. There is no event stream.")
	case r.Header.Get("Origin") != "":
		refuse(w, http.StatusForbidden, "Web pages can't use this.")
	case err != nil || kind != "application/json":
		refuse(w, http.StatusUnsupportedMediaType, "Send the message as application/json.")
	default:
		return true
	}
	return false
}

// receive reads one message, and leaves it in the request for the SDK.
func (s *Server[C]) receive(w http.ResponseWriter, r *http.Request) (message, bool) {
	var m message
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.settings.MaxMessage))
	if _, large := errors.AsType[*http.MaxBytesError](err); large {
		refuse(w, http.StatusRequestEntityTooLarge, "The message is too large.")
		return m, false
	}
	if err != nil {
		refuse(w, http.StatusBadRequest, "The message ended early.")
		return m, false
	}
	if json.Unmarshal(body, &m) != nil || m.Version != "2.0" || m.Method == "" {
		refuse(w, http.StatusBadRequest, "Send one JSON-RPC 2.0 message, an object, in each POST.")
		return m, false
	}
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return m, true
}

// lacks are the scopes that a call needs and its caller doesn't have. A key without its
// kind says nothing here, since finding out would tell whether the record exists.
func (s *Server[C]) lacks(who C, m message) []string {
	if m.Method != "tools/call" {
		return nil
	}
	var args struct {
		Resource string   `json:"resource"`
		Ref      string   `json:"ref"`
		Refs     []string `json:"refs"`
	}
	_ = json.Unmarshal(m.Params.Arguments, &args) //nolint:errcheck // The tool checks its arguments.
	if c := s.declared[m.Params.Name]; c != nil {
		if c.refuse != nil && c.refuse(who) != "" {
			return nil // The user would allow it for nothing.
		}
		return c.lacks(who)
	}
	var named []string
	switch m.Params.Name {
	case "find":
		named = append(named, args.Resource+":")
	case "get":
		named = append(named, args.Ref)
	case "wait":
		named = args.Refs
	}
	var list []string
	for _, text := range named {
		kind, _, ok := strings.Cut(strings.TrimSpace(text), ":")
		if res := s.kinds[kind]; ok && res != nil && !who.Allows(res.scope()) && !slices.Contains(list, res.scope()) {
			list = append(list, res.scope())
		}
	}
	return list
}

// callable are the tools to serve a message with. Describing them all takes longer than most
// calls, and only a listing needs that. A call needs only the one it names. A
// tool that the caller can't use says why, although their list leaves it out.
func (s *Server[C]) callable(who C, m message) []*tool[C] {
	switch m.Method {
	case "tools/list":
		return s.tools(who)
	case "tools/call":
	default:
		return nil
	}
	name, why := m.Params.Name, ""
	if c := s.declared[name]; c != nil {
		why = c.refusal(who)
	} else if scopes := s.lacks(who, m); len(scopes) > 0 {
		why = needs(name, scopes)
	}
	if why != "" {
		return []*tool[C]{{Name: name, Input: &schema{Type: "object"}, Reads: true, run: func(context.Context, C, sent) (any, error) {
			return nil, &Error{Code: Forbidden, Message: why}
		}}}
	}
	return slices.DeleteFunc(s.tools(who), func(t *tool[C]) bool { return t.Name != name })
}

// timeFor is how long a call can take.
func (s *Server[C]) timeFor(m message) time.Duration {
	if c := s.declared[m.Params.Name]; c != nil {
		return max(c.Time, s.settings.CallTime)
	}
	return s.settings.CallTime
}

// structuredSince is the first revision whose clients expect structuredContent.
const structuredSince = "2025-06-18"

// serve lets the SDK speak the protocol. It gets a server of this request's own, with
// what the caller may use, so nothing is shared between callers.
func (s *Server[C]) serve(w http.ResponseWriter, r *http.Request, who C, m message) {
	server := sdk.NewServer(&sdk.Implementation{Name: s.settings.Name, Version: s.settings.Version}, &sdk.ServerOptions{Instructions: s.settings.Instructions,
		Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}}})
	var crash atomic.Pointer[any]
	for _, t := range s.callable(who, m) {
		server.AddTool(&sdk.Tool{Name: t.Name, Description: t.Description, InputSchema: t.Input, Annotations: t.annotations()}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			// The SDK's context doesn't end for every client that leaves. This request's does.
			// A write goes on, and its answer waits for the same request ID.
			ctx := r.Context()
			if !t.Reads {
				ctx = context.WithoutCancel(ctx)
			}
			ctx, cancel := context.WithTimeout(ctx, s.timeFor(m))
			defer cancel()
			return s.answer(ctx, who, t, req, r.Header.Get("Mcp-Protocol-Version"), &crash) //nolint:contextcheck // See above.
		})
	}
	// Every answer is JSON, so a client that wants only that is fine.
	if accept := r.Header.Get("Accept"); accept == "" || strings.Contains(accept, "application/json") || strings.Contains(accept, "*/*") {
		r.Header.Set("Accept", "application/json, text/event-stream")
	}
	sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, PropagateRequestCancellation: true, MaxRequestBodyBytes: s.settings.MaxMessage,
		// It would refuse a proxy on this machine. Only a token opens this address, so a page that
		// points its own name here gets nothing.
		DisableLocalhostProtection: true,
	}).ServeHTTP(private{w, &crash}, r)
	if v := crash.Load(); v != nil {
		panic(*v) //nolint:forbidigo // It is the tool's own, for whatever handles this request's.
	}
}

func (t *tool[C]) annotations() *sdk.ToolAnnotations {
	return &sdk.ToolAnnotations{ReadOnlyHint: t.Reads, IdempotentHint: t.Idempotent, DestructiveHint: &t.Destructive, OpenWorldHint: &t.Outside}
}

// private keeps answers out of caches, since the SDK sets a weaker rule. After a panic it
// leaves the answer to whatever handles that.
type private struct {
	http.ResponseWriter
	crash *atomic.Pointer[any]
}

func (w private) WriteHeader(status int) {
	if w.crash.Load() == nil {
		w.Header().Set("Cache-Control", "no-store")
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w private) Write(data []byte) (int, error) {
	if w.crash.Load() != nil {
		return len(data), nil
	}
	w.Header().Set("Cache-Control", "no-store")
	return w.ResponseWriter.Write(data)
}

var errInternal = &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "Internal error"}

// withStack keeps where a tool failed, since its goroutine is gone when the panic is
// raised again. net/http looks for its own value, so that one stays as it is.
func withStack(v any) any {
	if _, has := v.(*report.Panic); has || v == http.ErrAbortHandler { //nolint:errorlint // As net/http compares it.
		return v
	}
	return &report.Panic{Value: v, Stack: debug.Stack()}
}

// answer runs a tool on the SDK's own goroutine, where a panic would end the process. It
// keeps one for the request's goroutine to raise again.
func (s *Server[C]) answer(ctx context.Context, who C, t *tool[C], req *sdk.CallToolRequest, version string, crash *atomic.Pointer[any]) (result *sdk.CallToolResult, err error) {
	defer func() {
		if v := recover(); v != nil {
			v = withStack(v)
			crash.Store(&v)
			result, err = nil, errInternal
		}
	}()
	raw := req.Params.Arguments
	args := map[string]any{}
	if len(raw) > 0 && string(raw) != "null" {
		value, err := parse(raw)
		fields, ok := value.(map[string]any)
		if err != nil || !ok {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "arguments must be an object"}
		}
		args = fields
	}
	in := sent{args: args, canAsk: canAsk(req, version), state: req.Params.RequestState}
	if reply, ok := req.Params.InputResponses[confirmKey].(*sdk.ElicitResult); ok {
		in.reply = reply.Action
	}
	data, more, failed := s.call(ctx, who, t, in)
	if asks, ok := more.(question); ok {
		return &sdk.CallToolResult{RequestState: asks.state, InputRequests: sdk.InputRequestMap{confirmKey: &sdk.ElicitParams{Mode: "form", Message: asks.text,
			RequestedSchema: jsontext.Value(`{"type":"object","properties":{}}`)}}}, nil
	}
	if data == nil {
		return nil, errInternal
	}
	result = &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(data)}}, IsError: failed}
	if seen, ok := more.(illustrated); ok {
		for _, image := range seen.images {
			result.Content = append(result.Content, &sdk.ImageContent{Data: image.Data, MIMEType: image.Type})
		}
	}
	if version >= structuredSince {
		result.StructuredContent = data
	}
	return result, nil
}

const (
	confirmKey = "confirm"
	// askingSince is the first revision that lets a tool ask without a session.
	askingSince = "2026-07-28"
)

func canAsk(req *sdk.CallToolRequest, version string) bool {
	can := req.ClientCapabilities()
	return version >= askingSince && can != nil && can.Elicitation != nil && (can.Elicitation.Form != nil || can.Elicitation.URL == nil)
}

// call runs a tool. More is a question or images. The result is nil if something is broken
// that an agent can't mend.
func (s *Server[C]) call(ctx context.Context, who C, t *tool[C], in sent) (result jsontext.Value, more any, failed bool) {
	args := in.args
	started := time.Now()
	outcome := "ok"
	var value any
	err := t.Input.check(args, "")
	if err == nil {
		value, err = t.run(ctx, who, in)
	}
	if err != nil {
		explained := s.explain(err)
		if t.Reads && report.IsOnly(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			explained = &Error{Code: Timeout, Message: "this took too long; narrow the call, or try again"}
		}
		if explained != nil {
			value, failed, outcome, err = explained, true, string(explained.Code), nil
		}
	}
	if err == nil {
		switch v := value.(type) {
		case question:
			more, outcome = v, "asked"
		case illustrated:
			if more, err = v, v.check(); err == nil {
				result, err = encode(v.facts)
			}
		default:
			result, err = encode(v)
		}
	}
	if t.Reads && report.IsOnly(err, context.Canceled) && errors.Is(ctx.Err(), context.Canceled) {
		result, more, outcome = nil, nil, "left" // Nobody waits for the answer.
	} else if err != nil {
		result, more, outcome = nil, nil, "error"
		report.Send(ctx, err, report.Options{Unhandled: true, Source: "mcp"})
	}
	// What was sent can hold personal details, so only its digest is logged.
	sum, _ := s.digest(args) //nolint:errcheck // They came from JSON.
	slog.InfoContext(ctx, "grail.mcp.call", "actor", who.Actor(), "tool", t.Name, "refs", s.mentioned(args), "args", sum,
		"outcome", outcome, "duration_ms", time.Since(started).Milliseconds())
	return result, more, failed
}

func (s *Server[C]) explain(err error) *Error {
	if e := known(err); e != nil {
		return e
	}
	if s.settings.Explain == nil || !report.Single(err) {
		return nil
	}
	return s.settings.Explain(err)
}

// mentioned are the refs among a call's arguments, for the log.
func (s *Server[C]) mentioned(args map[string]any) []string {
	list := []string{}
	add := func(value any) {
		text, _ := value.(string)
		match := refs.FindStringSubmatch(text)
		if match == nil || len(list) == 20 {
			return
		}
		if res := s.kinds[match[1]]; res != nil && res.about().Shape.MatchString(match[2]) {
			list = append(list, text)
		}
	}
	for _, name := range sortedKeys(args) {
		many, _ := args[name].([]any)
		for _, value := range append(many, args[name]) {
			add(value)
		}
	}
	return list
}
