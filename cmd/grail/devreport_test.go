package main

import (
	"encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReport(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	source := "package main\n" + strings.Repeat("// filler\n", 28) + "func far() {}\n" + strings.Repeat("// filler\n", 29) + "func start() { near() }\nfunc near() { panic(`x`) }\n"
	for name, text := range map[string]string{
		"go.mod":  "module example.com/shop\n\ngo 1.27.5\n\nrequire (\n\tgithub.com/mbriggs/grail v0.1.0\n)\n",
		"main.go": source,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := newAppSource(dir, func(string) string { return "" })
	b := buildStatus{
		Title: "Panic", Detail: "bad ```` fence", Failed: true, Route: "GET /x", RequestID: "REQUEST",
		Stack: "goroutine 1 [running]:\nexample.com/shop.near()\n\texample.com/shop/main.go:61 +0x1\nexample.com/shop.start()\n\texample.com/shop/main.go:60 +0x1\n" +
			"example.com/shop.far()\n\texample.com/shop/main.go:30 +0x1\nnet/http.HandlerFunc.ServeHTTP(0x0)\n\tnet/http/server.go:2362 +0x38\n",
		Request: &requestInfo{Method: "GET", Path: "/x", Status: 500, Answer: []field{{Name: "X", Value: "y"}}, Curl: "curl 'http://localhost/x'", Parameters: []field{{Name: "q", Value: "<b>", From: "query"}}},
	}
	s.explain(&b)
	for _, want := range []string{
		"(go.mod: Grail v0.1.0, Go 1.27.5 or later)", "`````\nbad ```` fence\n`````", "Route: `GET /x`", "`REQUEST`", "## main.go, line 61\n\n```go\n", ">   61  func near()",
		"    36  // filler", "    60  func start()", "## main.go, line 30", "net/http/server.go:2362  http.HandlerFunc.ServeHTTP", "```sh\ncurl 'http://localhost/x'\n```", filteredText,
	} {
		if !strings.Contains(b.Markdown, want) {
			t.Errorf("missing %q in %s", want, b.Markdown)
		}
	}
	var got report
	if err := json.Unmarshal([]byte(b.JSON), &got); err != nil {
		t.Fatal(err, b.JSON)
	}
	if got.Kind != "panic" || got.Error != b.Detail || got.Route != "GET /x" || got.RequestID != "REQUEST" || got.Grail != "v0.1.0" || got.Go != "1.27.5" ||
		len(got.Trace) != 4 || got.Trace[0].File != "main.go" || got.Trace[0].Line != 61 || got.Trace[3].File != "net/http/server.go" || got.Trace[3].Line != 2362 || !got.Trace[0].App || got.Trace[3].App || len(got.Errors) != 0 || len(got.Source) != 2 || got.Source[0].FirstLine != 36 ||
		!strings.HasSuffix(got.Source[0].Code, "func near() { panic(`x`) }") || got.Request.Curl != b.Request.Curl || got.Response == nil || got.Response.Status != 500 || len(got.Response.Headers) != 1 || !strings.Contains(b.JSON, `"value": "<b>"`) {
		t.Errorf("%s", b.JSON)
	}
	// near and start share an excerpt.
	if strings.Contains(b.Markdown, "line 60") || strings.Contains(b.Markdown, dir) {
		t.Error("repeated source or showed a local path", b.Markdown)
	}
	// The second excerpt on the page runs past the first one's wider context.
	b = buildStatus{Title: "Build failed", Detail: "main.go:30:1: one\nmain.go:53:1: two\n"}
	if s.explain(&b); !strings.Contains(b.Markdown, "\n    58  ") || !strings.Contains(b.Markdown, "## main.go, line 53") {
		t.Error("left out code that the page shows", b.Markdown)
	}
	if !strings.Contains(b.JSON, `"message": "two"`) || !strings.Contains(b.JSON, `"line": 53`) {
		t.Error(b.JSON)
	}
	decode := func(b *buildStatus) (got report) {
		t.Helper()
		s.explain(b)
		if err := json.Unmarshal([]byte(b.JSON), &got); err != nil {
			t.Fatal(err, b.JSON)
		}
		return got
	}
	if got := decode(&b); got.ErrorsTruncated || got.SourceTruncated || got.Errors[0].Column != 1 {
		t.Error(b.JSON)
	}
	b = buildStatus{Title: "Build failed", Detail: "main.go:30:6: bad \xff\n" + strings.Repeat("main.go:30: one\n", maxIssues)}
	if got := decode(&b); !got.ErrorsTruncated || got.Errors[0].Column != 6 || got.Errors[1].Column != 0 {
		t.Error(b.JSON)
	}
	var long strings.Builder
	for i := range reportSources + 1 {
		name := string(rune('a'+i)) + ".go"
		if err := os.WriteFile(filepath.Join(dir, name), []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		long.WriteString(name + ":1:1: broken\n")
	}
	b = buildStatus{Title: "Build failed", Detail: long.String()}
	if got := decode(&b); !got.SourceTruncated || got.ErrorsTruncated {
		t.Error(b.JSON)
	}
	// The app's own function stays marked when its file has since moved.
	b = buildStatus{Title: "Panic", Detail: "boom", Stack: "goroutine 1 [running]:\nexample.com/shop.old()\n\texample.com/shop/old.go:3 +0x1\nexample.com/shopping.Run()\n\texample.com/shopping/run.go:3 +0x1\n"}
	if got := decode(&b); len(got.Trace) != 2 || !got.Trace[0].App || got.Trace[1].App {
		t.Error(b.JSON)
	}
	b = buildStatus{Title: "Application error", Detail: "no such table", Failed: true}
	if s.explain(&b); !strings.Contains(b.Markdown, "Start with the code behind the route") || strings.Contains(b.Markdown, "## Trace") {
		t.Error(b.Markdown)
	}
	b = buildStatus{Title: "Panic", Detail: "boom", Stack: "unreadable [truncated]"}
	if s.explain(&b); !strings.Contains(b.Markdown, "unreadable") {
		t.Error(b.Markdown)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/shop // the shop\ngo 1.27.5 // pinned\nrequire github.com/mbriggs/grail v0.0.0\nreplace (\n\tgithub.com/mbriggs/grail => ../private-grail\n)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	moved := newAppSource(dir, func(string) string { return "" })
	replaced := moved.report(&b)
	if moved.module != "example.com/shop" || replaced.Grail != "" || !replaced.GrailReplaced {
		t.Errorf("%+v", replaced)
	}
	if got := replaced.versions(); got != " (go.mod: Grail from a replace directive, Go 1.27.5 or later)" {
		t.Error(got)
	}
	for value, want := range map[string]field{
		filteredText:                    {Name: "q", Value: filteredText},
		"x" + truncatedText:             {Name: "q", Value: "x" + truncatedText},
		strings.Repeat("x", maxValue+1): {Name: "q", Value: strings.Repeat("x", maxValue) + truncatedText, Truncated: true},
	} {
		if got := shown("q", value, ""); got != want {
			t.Errorf("%+v", got)
		}
	}
	if got := shown("password", "x", ""); !got.Redacted || got.Truncated {
		t.Errorf("%+v", got)
	}
	if got := headerFields(http.Header{"Referer": {"http://localhost/x?token=1"}, "Location": {"http://localhost/x?a=1"}}, nil); got[0].Redacted || !got[1].Redacted {
		t.Errorf("%+v", got)
	}
	if got := (&report{Go: "1.27.5"}).versions(); got != " (go.mod: Go 1.27.5 or later)" {
		t.Error(got)
	}
}
