package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func testSource(t *testing.T, editor string) appSource {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "my app & co")
	for name, text := range map[string]string{
		"go.mod":                          "module example.com/shop\n",
		"main.go":                         "package main\n\nfunc main() {\n\tstart(\"five\")\n}\n",
		"odd name.go":                     "package main\n",
		"notes.txt":                       "private\n",
		"web/views/products/a.html.grail": "<ul>\n<li>{{ row.Nmae }}</li>\n",
		"../secret.go":                    "package secret\n",
	} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(base, "secret.go"), filepath.Join(dir, "linked.go")); err != nil {
		t.Skip(err)
	}
	// Compilers may report the real directory behind a linked one.
	link := filepath.Join(base, "link & co")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	return newAppSource(link, func(key string) string { return map[string]string{"GRAIL_EDITOR": editor}[key] })
}

func TestSourceIssues(t *testing.T) {
	t.Parallel()
	s := testSource(t, "idea")
	for text, want := range map[string]string{
		"# example.com/shop\n./main.go:4:8: cannot use \"five\"\n\thave string\n\twant int": "main.go:4 [\"five\"] cannot use \"five\"\nhave string\nwant int",
		"vet: ./main.go:4:2: bad call":                  "main.go:4 [start] vet: bad call",
		"odd name.go:1:1: bad package":                  "odd name.go:1 [package] bad package",
		filepath.Join(s.real, "main.go") + ":1: broken": "main.go:1 [] broken",
		"products/a.html.grail:2:5: unknown field Nmae": "web/views/products/a.html.grail:2 [{{ row.Nmae }}] unknown field Nmae",
		"../secret.go:1:1: escaped":                     "",
		"linked.go:1:1: escaped":                        "",
		"notes.txt:1:1: not source":                     "",
		"main.go:99:1: past the end":                    "",
		"main.go:99999999999999999999:1: overflow":      "",
		"no location":                                   "",
	} {
		b := buildStatus{Title: "Build failed", Detail: text}
		s.explain(&b)
		got := ""
		for _, i := range b.Issues {
			got = i.Source.Path + ":"
			for _, l := range i.Source.Lines {
				if l.Active {
					got += strconv.Itoa(l.Number) + " [" + sourceLine{Mark: l.Mark}.text() + "] " + i.Message
				}
			}
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
	// A returned error may quote user input. It says nothing about source.
	b := buildStatus{Title: "Application error", Detail: "bad value: main.go:4: x", Failed: true}
	if s.explain(&b); len(b.Issues) != 0 || !b.Unlocated() {
		t.Error("showed source for a returned error")
	}
}

func TestSourceFrames(t *testing.T) {
	t.Parallel()
	s := testSource(t, "")
	b := buildStatus{Title: "Panic", Detail: "boom", Failed: true, Stack: strings.Join([]string{
		"goroutine 1 [running]:", "runtime/debug.Stack()", "\truntime/debug/stack.go:26 +0x64",
		"panic({0x1?, 0x2?})", "\truntime/panic.go:859 +0x120",
		"example.com/shop.start({0x1, 0x2})", "\texample.com/shop/main.go:4 +0x68",
		"net/http.HandlerFunc.ServeHTTP(0x0?)", "\tnet/http/server.go:2362 +0x38",
		"created by example.com/shop.main in goroutine 1", "\t" + filepath.Join(s.dir, "main.go") + ":3 +0x1", "[truncated]",
	}, "\n")}
	s.explain(&b)
	if len(b.Frames) != 3 || len(b.AppFrames) != 2 || b.AppFrames[0].Func != "shop.start" || b.AppFrames[1].Where != "main.go:3" {
		t.Fatalf("%+v", b.Frames)
	}
	var page strings.Builder
	if err := statusPage.Execute(&page, &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page.String(), `aria-label="Copy stack trace">Copy</button><textarea hidden>goroutine 1 [running]:`) {
		t.Error("no button copies Go's own trace")
	}
	// Choosing a function shows its source, so the two must stay paired.
	for _, want := range []string{
		"Start of the trace", `id="source-0">`, `id="source-1" class="off">`, `<li class="lib"><div class="frame"><span>http.HandlerFunc.ServeHTTP</span><span>net/<wbr>http/<wbr>server.go:2362</span>`,
		`data-source="source-0" aria-controls="source-0" aria-pressed="true"><span>shop.start</span>`, `data-source="source-1" aria-controls="source-1" aria-pressed="false"><span>shop.main</span>`,
	} {
		if !strings.Contains(page.String(), want) {
			t.Errorf("missing %q in %s", want, page.String())
		}
	}
	if b.Headline() != "boom" || b.Issues[0].Source.Line != 4 {
		t.Fatalf("%q %+v", b.Headline(), b.Issues)
	}
	// The page can show either function, so the copy has the source of both.
	for _, want := range []string{">    4  \tstart(\"five\")", "    3  func main", "main.go:3  shop.main"} {
		if !strings.Contains(b.Markdown, want) {
			t.Errorf("missing %q in %s", want, b.Markdown)
		}
	}
}

func TestSourceShortTraces(t *testing.T) {
	t.Parallel()
	s := testSource(t, "")
	library := "net/http.HandlerFunc.ServeHTTP(0x0?)\n\tnet/http/server.go:2362 +0x38"
	render := func(stack string) (string, string) {
		t.Helper()
		b := buildStatus{Title: "Panic", Detail: "boom", Failed: true, Stack: "goroutine 1 [running]:\n" + stack}
		s.explain(&b)
		var page strings.Builder
		if err := statusPage.Execute(&page, &b); err != nil {
			t.Fatal(err)
		}
		return page.String(), b.Markdown
	}
	// There is nothing to choose between with one function.
	page, _ := render("example.com/shop.start()\n\texample.com/shop/main.go:4 +0x68\n" + library)
	if strings.Contains(page, "data-source=") || !strings.Contains(page, `<div class="frame on"><span>shop.start</span>`) {
		t.Error("offered a choice of one function", page)
	}
	if _, report := render(library); !strings.Contains(report, "net/http/server.go:2362") {
		t.Error("left the only trace out of the copy", report)
	}
	var empty strings.Builder
	b := buildStatus{Title: "Panic", Failed: true, Stack: "goroutine 1 [running]:\n" + library} // panic("")
	s.explain(&b)
	if err := statusPage.Execute(&empty, &b); err != nil || !strings.Contains(empty.String(), "http.HandlerFunc.ServeHTTP") {
		t.Error("an empty message hid the trace", err)
	}
}

func TestSourceEditor(t *testing.T) {
	t.Parallel()
	for editor, want := range map[string]string{
		"nvim": "", "javascript:{path}": "", "JavaScript://%0aalert(1)//{path}": "", "data://{path}": "", "javascript:alert(1)//http://{path}": "", " javascript://x/{path}": "", "{path}://x": "", "": "",
		"/usr/local/bin/subl -w": "subl://open?url=file:///", "mate": "txmt://open?url=file:///", "mvim": "mvim://open?url=file:///",
		"cursor": "cursor://file/", "windsurf": "windsurf://file/", "zed": "zed://file/", "goland": "goland://open?file=/",
		"code --wait":             "vscode://file/",
		"idea":                    "idea://open?file=/",
		"mine://{path}?at={line}": "mine:///",
	} {
		s := testSource(t, editor)
		link := string(s.link("main.go", 4))
		if want == "" && link != "" || !strings.HasPrefix(link, want) || want != "" && !strings.Contains(link, "/link%20%26%20co/main.go") {
			t.Errorf("%q: %q", editor, link)
		}
	}
}

func TestSourceMarks(t *testing.T) {
	t.Parallel()
	s := testSource(t, "")
	for name, tc := range map[string]struct{ text, location, want string }{
		"rune.html.grail":  {"<p>Café €{{ row.Nmae }}</p>\n", "1:10", "{{ row.Nmae }}"},
		"brace.html.grail": {`{{ f("}}") }}<p>` + "\n", "1:1", `{{ f("}}") }}`},
		"byte.go":          {"var é = missing\n", "1:10", "missing"},
		"quote.go":         {`x("a\"b")` + "\n", "1:3", `"a\"b"`},
	} {
		if err := os.WriteFile(filepath.Join(s.dir, name), []byte(tc.text), 0600); err != nil {
			t.Fatal(err)
		}
		b := buildStatus{Title: "Build failed", Detail: name + ":" + tc.location + ": wrong"}
		s.explain(&b)
		if len(b.Issues) != 1 {
			t.Fatalf("%s: %+v", name, b.Issues)
		}
		if got := (sourceLine{Mark: b.Issues[0].Source.Lines[0].Mark}).text(); got != tc.want {
			t.Errorf("%s: marked %q, want %q", name, got, tc.want)
		}
	}
}

func TestSourceClaims(t *testing.T) {
	t.Parallel()
	s := testSource(t, "")
	missing := buildStatus{Title: "Template error", Detail: "missing template products/gone", Failed: true}
	if s.explain(&missing); missing.Unlocated() {
		t.Error("blamed Go for a template error")
	}
	for text, want := range map[string]string{
		strings.Repeat("main.go:1:1: broken\n", maxIssues):                          "10 errors",
		strings.Repeat("main.go:1:1: broken\n", maxIssues+3):                        "More than 10 errors",
		strings.Repeat("main.go:1:1: broken\n", 2) + "main.go:2:1: too many errors": "More than 2 errors",
	} {
		b := buildStatus{Title: "Build failed", Detail: text}
		if s.explain(&b); b.Headline() != want {
			t.Errorf("got %q, want %q", b.Headline(), want)
		}
	}
}

func TestStatusPageShapes(t *testing.T) {
	t.Parallel()
	s := testSource(t, "")
	const stack = "goroutine 1 [running]:\nexample.com/shop.start()\n\texample.com/shop/main.go:4 +0x68\n"
	for name, tc := range map[string]struct {
		wants, not []string
		b          buildStatus
	}{
		"one line fills the page": {
			b:     buildStatus{Title: "Build failed", Detail: "go: go.mod file not found", RequestID: "REQUEST"},
			wants: []string{`class="alone"`, "go.mod file not found</h1>", "REQUEST"}, not: []string{"<main", "see the terminal"},
		},
		"hidden output":     {b: buildStatus{Title: "Build failed"}, wants: []string{`class="alone"`, "see the terminal"}, not: []string{"<main"}},
		"rebuilding":        {b: buildStatus{Title: "Rebuilding", Reload: true}, wants: []string{`class="waiting alone"`}, not: []string{"see the terminal"}},
		"many short lines":  {b: buildStatus{Title: "Panic", Detail: "a\nb\nc", Stack: stack}, wants: []string{`<h1 class="long"`}},
		"an empty message":  {b: buildStatus{Title: "Panic", Stack: stack}, wants: []string{">Panic</h1>", "shop.start", "<main"}, not: []string{"see the terminal"}},
		"a returned error":  {b: buildStatus{Title: "Application error", Detail: "boom", Request: &requestInfo{Method: "GET"}}, wants: []string{"<main"}, not: []string{"alone\""}},
		"unreadable output": {b: buildStatus{Title: "Build failed", Detail: "one\ntwo"}, wants: []string{"<main", "one\ntwo</pre>"}},
	} {
		s.explain(&tc.b)
		var page strings.Builder
		if err := statusPage.Execute(&page, &tc.b); err != nil {
			t.Fatal(name, err)
		}
		for _, want := range tc.wants {
			if !strings.Contains(page.String(), want) {
				t.Errorf("%s: missing %q", name, want)
			}
		}
		for _, not := range tc.not {
			if strings.Contains(page.String(), not) {
				t.Errorf("%s: has %q", name, not)
			}
		}
	}
}
