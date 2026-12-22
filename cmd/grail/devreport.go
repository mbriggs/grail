package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	reportContext = 25 // Enough to hold most functions.
	reportSources = 8
)

// report is everything the page knows about a failure. Both exports come
// from it, so they always agree.
type report struct {
	title string

	Kind      string          `json:"kind"` // panic, application_error, template_error, build_failed, app_stopped, worker_panic, worker_stopped, no_route, wrong_method, form_refused or routes.
	Error     string          `json:"error"`
	Route     string          `json:"route,omitempty"`
	RequestID string          `json:"request_id,omitempty"`
	Grail     string          `json:"grail_version,omitempty"` // Versions are the ones in go.mod.
	Go        string          `json:"minimum_go_version,omitempty"`
	Request   *requestInfo    `json:"request,omitzero"`
	Response  *reportResponse `json:"response,omitzero"`
	Stack     string          `json:"stack,omitempty"` // Set when Trace could not be read.
	Errors    []reportError   `json:"errors,omitempty"`
	Causes    []reportCause   `json:"causes,omitempty"` // The errors inside Error, from the outside in.
	Source    []reportSource  `json:"source,omitempty"`
	Trace     []reportFrame   `json:"trace,omitempty"`
	Returned  *reportFrame    `json:"returned_by,omitempty"` // The function that returned the error, from its first line.
	Routes    []reportRoute   `json:"routes,omitempty"`      // Set when no route took the request.

	// GrailReplaced means that go.mod uses another copy of Grail.
	GrailReplaced   bool `json:"grail_replaced,omitzero"`
	ErrorsTruncated bool `json:"errors_truncated,omitzero"`
	CausesTruncated bool `json:"causes_truncated,omitzero"`
	SourceTruncated bool `json:"source_truncated,omitzero"`
	TraceTruncated  bool `json:"trace_truncated,omitzero"`
	RoutesTruncated bool `json:"routes_truncated,omitzero"`
}

type reportResponse struct {
	Headers []field `json:"headers,omitempty"`
	Status  int     `json:"status"`
}

// reportError is one located build or template error.
type reportError struct {
	Message string `json:"message"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Column  int    `json:"column,omitzero"` // In bytes from 1, as Go counts.
}

type reportSource struct {
	File      string `json:"file"`
	Code      string `json:"code"`
	Line      int    `json:"line"`
	FirstLine int    `json:"first_line"`
}

type reportRoute struct {
	Pattern string `json:"pattern"`
	Method  string `json:"method"` // Any for a pattern without one.
	Path    string `json:"path"`
	Handler string `json:"handler,omitempty"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitzero"`

	SetupFile string `json:"setup_file,omitempty"`
	SetupLine int    `json:"setup_line,omitzero"`
}

func (r reportRoute) String() string {
	text := r.Pattern
	if r.Handler != "" {
		text += "  " + r.Handler
	}
	if r.File != "" {
		text += fmt.Sprintf("  %s:%d", r.File, r.Line)
	}
	if r.SetupFile != "" {
		text += fmt.Sprintf("  (set up at %s:%d)", r.SetupFile, r.SetupLine)
	}
	return text
}

type reportFrame struct {
	Function string `json:"function"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	App      bool   `json:"app"`
}

func (s appSource) report(b *buildStatus) *report {
	r := &report{
		title: b.Title, Kind: strings.ReplaceAll(strings.ToLower(b.Title), " ", "_"), Error: strings.TrimSpace(b.Detail), Route: b.Route, RequestID: b.RequestID,
		Grail: s.grailVersion, GrailReplaced: s.grailReplaced, Go: s.goVersion, Request: b.Request,
		ErrorsTruncated: b.More, TraceTruncated: b.Truncated(), Causes: b.Causes, CausesTruncated: b.MoreCauses,
	}
	if b.Help != "" {
		r.Error += "\n\n" + b.Help
	}
	if b.Miss != nil {
		if b.Miss.Problem != "" {
			r.Error += "\n\nFix this too: " + b.Miss.Problem + "."
		}
		r.Routes, r.RoutesTruncated = b.Miss.Routes, b.Miss.More
	}
	if b.Request != nil {
		r.Response = &reportResponse{Headers: b.Request.Answer, Status: b.Request.Status}
	}
	if b.Stack == "" && b.Returned == nil {
		for _, i := range b.Issues {
			r.Errors = append(r.Errors, reportError{Message: i.Message, File: i.Source.Path, Line: i.Source.Line, Column: i.Source.Column})
		}
	}
	sources, more := s.wider(b.sources())
	r.SourceTruncated = more
	for _, e := range sources {
		lines := make([]string, 0, len(e.Lines))
		for _, l := range e.Lines {
			lines = append(lines, l.text())
		}
		r.Source = append(r.Source, reportSource{File: e.Path, Line: e.Line, FirstLine: e.Lines[0].Number, Code: strings.Join(lines, "\n")})
	}
	frames := b.Frames
	if a := b.Returned; a != nil {
		r.Returned, frames = &reportFrame{Function: a.Func, File: a.File, Line: a.Line, App: true}, nil
	}
	for _, f := range frames {
		r.Trace = append(r.Trace, reportFrame{Function: f.Func, File: f.File, Line: f.Line, App: f.App})
	}
	if len(r.Trace) == 0 {
		r.Stack = strings.TrimSpace(b.Stack)
	}
	return r
}

// start says where to begin looking for a returned error.
func (r *report) start() string {
	switch {
	case r.Returned != nil:
		return fmt.Sprintf("`%s` returned this one. It starts in %s on line %d.", r.Returned.Function, r.Returned.File, r.Returned.Line)
	case len(r.Trace) != 0:
		return "The trace starts where the app passed this one to web.Failure."
	}
	return "Start with the code behind the route."
}

func (r *report) json() string {
	// Compiler and driver messages can hold any bytes. Nothing else can fail.
	data, _ := json.Marshal(r, jsontext.WithIndent("  "), jsontext.AllowInvalidUTF8(true))
	return string(data) + "\n"
}

// markdown explains the failure to a person or a language model that may not
// have the code.
func (r *report) markdown() string {
	var out strings.Builder
	fmt.Fprintf(&out, "# %s in a Go web app\n\nThe app uses the Grail framework%s and was running under `grail server`, the development server.\n", r.title, r.versions())
	block := func(name, language, text string) {
		if text != "" {
			f := fence(text)
			fmt.Fprintf(&out, "\n## %s\n\n%s%s\n%s\n%s\n", name, f, language, strings.TrimRight(text, "\n"), f)
		}
	}
	block("Error", "", r.Error)
	causes := "Errors inside it, from the outside in"
	if r.CausesTruncated {
		causes = "Some of the errors inside it, from the outside in"
	}
	lines := make([]string, 0, len(r.Causes))
	for _, c := range r.Causes {
		lines = append(lines, c.String())
	}
	block(causes, "", strings.Join(lines, "\n"))
	if r.Route != "" {
		fmt.Fprintf(&out, "\nRoute: `%s`\n", r.Route)
	}
	if r.RequestID != "" {
		fmt.Fprintf(&out, "\nRequest ID, also in the server's log: `%s`\n", r.RequestID)
	}
	if r.Kind == "application_error" {
		out.WriteString("\nGo errors don't record the line they started on. " + r.start() + "\n")
	}
	for _, s := range r.Source {
		var code strings.Builder
		for i, line := range strings.Split(s.Code, "\n") {
			pointer := " "
			if s.FirstLine+i == s.Line {
				pointer = ">"
			}
			fmt.Fprintf(&code, "%s %4d  %s\n", pointer, s.FirstLine+i, line)
		}
		block(fmt.Sprintf("%s, line %d", s.File, s.Line), strings.TrimPrefix(path.Ext(s.File), "."), code.String())
	}
	trace := "Trace"
	if r.TraceTruncated {
		trace = "Start of the trace"
	}
	lines = lines[:0]
	for _, f := range r.Trace {
		lines = append(lines, fmt.Sprintf("%s:%d  %s", f.File, f.Line, f.Function))
	}
	block(trace, "", strings.Join(lines, "\n")+r.Stack)
	routes := "Routes"
	if r.RoutesTruncated {
		routes = "Some of the routes"
	}
	lines = lines[:0]
	for _, route := range r.Routes {
		lines = append(lines, route.String())
	}
	block(routes, "", strings.Join(lines, "\n"))
	if r.Request != nil {
		block("Request", "", r.Request.Text())
		block("Repeat the request", "sh", r.Request.Curl)
		out.WriteString("\nThe request values came from a browser. Private ones read " + filteredText + ".\n")
	}
	return out.String()
}

func (r *report) versions() string {
	var known []string
	if r.GrailReplaced {
		known = append(known, "Grail from a replace directive")
	} else if r.Grail != "" {
		known = append(known, "Grail "+r.Grail)
	}
	if r.Go != "" {
		known = append(known, "Go "+r.Go+" or later")
	}
	if len(known) == 0 {
		return ""
	}
	return " (go.mod: " + strings.Join(known, ", ") + ")"
}

// wider rereads each excerpt with more context. Functions close together
// share one. More reports that some were left out.
func (s appSource) wider(sources []*excerpt) (out []*excerpt, more bool) {
	for _, e := range sources {
		if slices.ContainsFunc(out, func(o *excerpt) bool { return o.Path == e.Path && o.holds(e) }) {
			continue
		}
		if len(out) == reportSources {
			return out, true
		}
		if wide := s.excerptAround(e.Path, e.Line, 0, reportContext); wide != nil {
			out = append(out, wide)
		}
	}
	return out, false
}

func (e *excerpt) holds(other *excerpt) bool {
	return other.Lines[0].Number >= e.Lines[0].Number && other.Lines[len(other.Lines)-1].Number <= e.Lines[len(e.Lines)-1].Number
}

var backticks = regexp.MustCompile("`{3,}")

// fence returns a Markdown fence that the text cannot close.
func fence(text string) string {
	longest := "``"
	for _, run := range backticks.FindAllString(text, -1) {
		if len(run) > len(longest) {
			longest = run
		}
	}
	return longest + "`"
}
