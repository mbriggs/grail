package main

import (
	"cmp"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/deverror"
)

func TestCauseChecks(t *testing.T) {
	t.Parallel()
	s := appSource{module: "example.com/shop"}
	for _, tc := range []struct{ kind, pkg, name, want string }{
		{kind: "*sqlite.Error", pkg: "modernc.org/sqlite", want: "errors.AsType[*sqlite.Error](err)"},
		{kind: "syscall.Errno", pkg: "syscall", want: "errors.AsType[syscall.Errno](err)"},
		{kind: "syscall.Errno", pkg: "syscall", name: "fs.ErrNotExist", want: "errors.Is(err, fs.ErrNotExist)"},
		{kind: "*product.StockError", pkg: "example.com/shop/internal/product", want: "errors.AsType[*product.StockError](err)"},
		{kind: "*z.Error", pkg: "example.com/shop/domain/internal/z"},
		{kind: "*z.Error", pkg: "example.com/shopping/internal/z"},
		{kind: "*poll.Error", pkg: "internal/poll"},
		{kind: "*main.Error", pkg: "main"},
		{kind: "*shop.Error", pkg: "example.com/shop/internal", want: "errors.AsType[*shop.Error](err)"},
		{kind: "hpack.DecodingError", pkg: "vendor/golang.org/x/net/http2/hpack"},
		{kind: "*shop_test.Error", pkg: "example.com/shop_test"},
		{kind: "*fmt.wrapError", pkg: "fmt"},
		{kind: "z.Error[example.com/shop/a.T]", pkg: "example.com/shop/z"},
		{kind: "struct { error }"},
	} {
		if got, pkg := s.check(deverror.Cause{Type: tc.kind, Package: tc.pkg, Name: tc.name, NamePackage: "io/fs"}); got != tc.want || got != "" && pkg != cmp.Or(map[string]string{"fs.ErrNotExist": "io/fs"}[tc.name], tc.pkg) {
			t.Errorf("%s in %s: got %q, want %q", tc.kind, tc.pkg, got, tc.want)
		}
	}
	plain := deverror.Cause{Message: "boom", Type: "*errors.errorString"}
	if got := s.causes(deverror.Detail{Causes: []deverror.Cause{plain}}); got != nil {
		t.Error("repeated the headline", got)
	}
}

func TestCausePage(t *testing.T) {
	t.Parallel()
	s := testSource(t, "")
	b := buildStatus{Title: "Application error", Detail: "save: <full>\nclosed", Failed: true}
	b.Causes = s.causes(deverror.Detail{Causes: []deverror.Cause{
		{Message: "save", Type: "*fmt.wrapError", Package: "fmt"},
		{Type: "*errors.joinError", Package: "errors", Joined: 2},
		{Message: "<full>", Type: "*sqlite.Error", Package: "modernc.org/sqlite", Branch: 1, Depth: 1},
		{Message: "closed", Type: "*errors.errorString", Name: "sql.ErrConnDone", NamePackage: "database/sql", Branch: 2, Depth: 1},
	}})
	s.explain(&b)
	var page strings.Builder
	if err := statusPage.Execute(&page, &b); err != nil {
		t.Fatal(err)
	}
	for text, wants := range map[string][]string{
		page.String(): {"Error chain</h2>", `<p class="added">save</p><p class="made">fmt.Errorf</p>`, "2 errors joined", `<div class="threads lanes"><ol class="thread" role="list">`, `aria-label="Copy errors.Is(err, sql.ErrConnDone)"`, `aria-label="Innermost error"`, `<p class="added">&lt;full&gt;</p>`, `<code>errors.Is(err, sql.ErrConnDone)</code>`, "Import <code>database/sql</code>", "Import <code>modernc.org/sqlite</code>"},
		b.Markdown:    {"## Errors inside it", "\n1. <full>  (*sqlite.Error)  check with errors.AsType[*sqlite.Error](err), which needs modernc.org/sqlite\n", "\n2 errors joined  (errors.Join)\n"},
		b.JSON:        {`"check": "errors.Is(err, sql.ErrConnDone)"`, `"depth": 1`, `"branch": 2`, `"joined": 2`, `"check_import": "database/sql"`, `"package": "modernc.org/sqlite"`},
	} {
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q in %s", want, text)
			}
		}
	}
}

func TestCauseThreads(t *testing.T) {
	t.Parallel()
	var draw func([]causeLink) string
	draw = func(thread []causeLink) string {
		var out strings.Builder
		for _, link := range thread {
			out.WriteString(link.Message)
			if link.Root {
				out.WriteString("*")
			}
			for _, branch := range link.Threads {
				out.WriteString("(" + draw(branch) + ")")
			}
		}
		return out.String()
	}
	at := func(name string, depth, branch int) reportCause {
		return reportCause{Message: name, Depth: depth, Branch: branch}
	}
	for want, list := range map[string][]reportCause{
		"":                  nil,
		"a*":                {at("a", 0, 0)},
		"abc*":              {at("a", 0, 0), at("b", 0, 0), at("c", 0, 0)},
		"ab(cd*)(e*)":       {at("a", 0, 0), at("b", 0, 0), at("c", 1, 1), at("d", 1, 0), at("e", 1, 2)},
		"a(b(c*)(d*))(ef*)": {at("a", 0, 0), at("b", 1, 1), at("c", 2, 1), at("d", 2, 2), at("e", 1, 2), at("f", 1, 0)},
	} {
		if got := draw(threads(list)); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	short := at("b", 0, 0)
	short.Cut = true
	if got := draw(threads([]reportCause{at("a", 0, 0), short})); got != "ab" {
		t.Error("marked a chain that was cut short as complete", got)
	}
	whole := buildStatus{Causes: []reportCause{at("a", 0, 0)}}
	cut := buildStatus{Causes: []reportCause{at("a"+deverror.Truncated, 0, 0)}}
	if !whole.Retold() || cut.Retold() || (&buildStatus{}).Retold() || (&buildStatus{Causes: whole.Causes, MoreCauses: true}).Retold() {
		t.Error("hid a message that the chain doesn't repeat")
	}
}

func TestCauseHeadline(t *testing.T) {
	t.Parallel()
	b := buildStatus{Title: "Application error", Detail: "\n😀 save: disk full\nextra\ndisk full"}
	found := []deverror.Cause{
		{Message: "😀 save", At: 1},
		{Message: "disk full\nextra", At: 12},
		{Message: "disk full", At: 28},
		{Message: "disk full", At: -1},
		{Message: "other", At: 12},
		{Message: "far", At: 9999},
	}
	b.Causes = appSource{}.causes(deverror.Detail{Causes: found})
	b.showInHeadline(found)
	for i, want := range [][2]int{{0, 7}, {9, 18}, {}, {}, {}, {}} {
		if got := [2]int{b.Causes[i].From, b.Causes[i].To}; got != want {
			t.Errorf("%d: got %v, want %v", i, got, want)
		}
	}
	if !strings.Contains(b.Causes[0].String()+reportCause{Message: "a", Cut: true}.String(), "isn't listed") {
		t.Error("did not say that an error was cut short")
	}
}

// Finding the source shortens the headline. A position past its end would
// stop the page's script.
func TestCauseHeadlineOfTemplateError(t *testing.T) {
	t.Parallel()
	const place, text = "web/views/products/a.html.grail:2:8: ", "row has no field Nmae"
	resp := &http.Response{StatusCode: http.StatusInternalServerError, Header: http.Header{}, Request: httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)}
	b := testSource(t, "").causeOf(resp, deverror.Detail{Title: "Template error", Message: "render: " + place + text, Causes: []deverror.Cause{
		{Message: "render", Type: "*fmt.wrapError"},
		{Message: place + text, Type: "*errors.errorString", At: len("render: ")},
	}}, false)
	if len(b.Issues) != 1 || len(b.Causes) != 2 {
		t.Fatalf("did not find the source: %+v", b)
	}
	for _, c := range b.Causes {
		if c.To > len(b.Headline()) {
			t.Errorf("%q ends at %d in %q", c.Message, c.To, b.Headline())
		}
	}
}

func TestReturnedErrorSource(t *testing.T) {
	t.Parallel()
	s := testSource(t, "")
	answer := func(d deverror.Detail) (buildStatus, string) {
		d.Title, d.Message = "Application error", "boom\nand more"
		resp := &http.Response{StatusCode: http.StatusInternalServerError, Header: http.Header{}, Request: httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)}
		b := s.causeOf(resp, d, false)
		var page strings.Builder
		if err := statusPage.Execute(&page, &b); err != nil {
			t.Fatal(err)
		}
		return b, page.String()
	}
	b, page := answer(deverror.Detail{ReturnedBy: "example.com/shop.main"})
	if b.Headline() != "boom" || len(b.AppFrames) != 1 || b.AppFrames[0].Line != 3 {
		t.Fatalf("%q %+v", b.Headline(), b.AppFrames)
	}
	for text, wants := range map[string][]string{
		page:       {"The function below returned this one", "<h2>Returned by</h2>", "main.go:3"},
		b.Markdown: {"`main` returned this one. It starts in main.go on line 3", ">    3  func main"},
		b.JSON:     {`"returned_by": {`, `"function": "main"`},
	} {
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q in %s", want, text)
			}
		}
	}
	// It isn't a trace, and the error isn't known to be on that line.
	if strings.Contains(page, "Copy stack trace") || strings.Contains(b.JSON, `"trace"`) || strings.Contains(b.JSON, `"errors"`) {
		t.Error("presented the function as a trace", b.JSON)
	}
	b, page = answer(deverror.Detail{Stack: "goroutine 1 [running]:\nexample.com/shop.main()\n\texample.com/shop/main.go:4 +0x1\n"})
	if !strings.Contains(page, "where your app reported this one") || !strings.Contains(page, "Copy stack trace") || !strings.Contains(b.Markdown, "passed this one to web.Failure") || !strings.Contains(b.JSON, `"trace"`) {
		t.Error("lost the trace", page)
	}
	for _, name := range []string{"", "example.com/other.Show", "example.com/shop.missing"} {
		if b, page = answer(deverror.Detail{ReturnedBy: name}); b.Returned != nil || !strings.Contains(b.Markdown, "code behind the route") || strings.Contains(page, "below") {
			t.Errorf("%q: %+v", name, b.Returned)
		}
	}
}
