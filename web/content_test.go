package web_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

func TestPrivateValidator(t *testing.T) {
	serve := func(method, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/timeline", nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		web.ServePrivate(w, r, "text/plain", []byte("body"))
		return w
	}
	first := serve("GET", "")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" || first.Header().Get("Cache-Control") != "private, no-cache" || first.Body.String() != "body" {
		t.Fatal(first)
	}
	for _, candidate := range []string{tag, "W/" + tag, `"other", ` + tag, "*"} {
		w := serve("GET", candidate)
		if w.Code != 304 || w.Body.Len() > 0 || w.Header().Get("ETag") != tag {
			t.Fatal(candidate, w)
		}
	}
	if w := serve("HEAD", `"other"`); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w)
	}
}

func TestPrivateRendering(t *testing.T) {
	version := []byte("timeline/version")
	serve := func(method string, h http.Header, status, calls int, body string) string {
		t.Helper()
		r := httptest.NewRequest(method, "/", nil)
		r.Header = h
		w := httptest.NewRecorder()
		w.Header().Set("Cache-Control", "no-store")
		rendered := 0
		err := web.Send(r.Context(), w, web.Private(r, "text/plain", version, func(out io.Writer) error {
			rendered++
			_, err := io.WriteString(out, "body")
			return err
		}))
		if err != nil || rendered != calls || w.Code != status || w.Body.String() != body {
			t.Fatalf("%s %v: %v status=%d renders=%d body=%q", method, h, err, w.Code, rendered, w.Body.String())
		}
		if status == 304 && (w.Header().Get("Content-Type") != "" || w.Header().Get("Cache-Control") != "private, no-cache") {
			t.Fatal(w.Header())
		}
		return w.Header().Get("ETag")
	}
	tag := serve("GET", nil, 200, 1, "body")
	if tag == "" {
		t.Fatal("missing validator")
	}
	for _, candidate := range []string{tag, "W/" + tag, `"other,tag", ` + tag, "*"} {
		for _, method := range []string{"GET", "HEAD"} {
			if got := serve(method, http.Header{"If-None-Match": {candidate}}, 304, 0, ""); got != tag {
				t.Fatal(got)
			}
		}
	}
	serve("GET", http.Header{"If-Match": {`"other"`}, "If-None-Match": {tag}}, 412, 0, "")
	serve("GET", http.Header{"If-None-Match": {tag}, "Range": {"bytes=0-1"}}, 304, 0, "")
	serve("GET", http.Header{"Range": {"bytes=0-1"}, "If-Range": {tag}}, 206, 1, "bo")
	serve("HEAD", http.Header{"If-None-Match": {`"other"`}}, 200, 1, "")
	version = []byte("timeline/changed")
	if got := serve("GET", http.Header{"If-None-Match": {tag}}, 200, 1, "body"); got == tag {
		t.Fatal("stale validator")
	}
}

func TestPrivateFailure(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	fault := errors.New("template failed")
	broken := func(out io.Writer) error {
		io.WriteString(out, "partial")
		return fault
	}
	for i, response := range []web.Response{
		web.Private(r, "text/plain", []byte("rev"), broken),
		web.Private(r, "text/plain", nil, broken),
		web.Private(r, "text/plain", []byte("rev"), nil),
	} {
		w := httptest.NewRecorder()
		w.Header().Set("Cache-Control", "no-store")
		err := web.Send(r.Context(), w, response)
		if err == nil || i == 0 && err != fault || w.Body.Len() != 0 || len(w.Header()) != 1 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(err, w)
		}
	}
}

// Let each implementation issue its own opaque tag for the same requests.
func TestRailsPrivateRendering(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cases := [][2]string{{"a", ""}, {"a", "TAG"}, {"a", `"other", TAG`}, {"a", "*"}, {"b", "TAG"}}
	var got [][2]int
	var tag string
	for _, tc := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		if tc[1] != "" {
			r.Header.Set("If-None-Match", strings.ReplaceAll(tc[1], "TAG", tag))
		}
		w := httptest.NewRecorder()
		calls := 0
		err := web.Send(r.Context(), w, web.Private(r, "text/plain", []byte(tc[0]), func(out io.Writer) error {
			calls++
			_, err := io.WriteString(out, "timeline")
			return err
		}))
		if err != nil {
			t.Fatal(err)
		}
		if tag == "" {
			tag = w.Header().Get("ETag")
		}
		got = append(got, [2]int{w.Code, calls})
	}
	data, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionpack/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionview/lib", "testdata/conditional.rb")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var want [][2]int
	if err := json.Unmarshal(out, &want); err != nil || !slices.Equal(got, want) {
		t.Fatalf("Go %v, Action Pack %s: %v", got, out, err)
	}
}
