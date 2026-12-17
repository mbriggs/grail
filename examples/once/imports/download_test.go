package imports

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
)

type downloadTransport func(*http.Request) (*http.Response, error)

func (f downloadTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDownload(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		redirects  int
		size       int64
		want       bool
	}{
		{"notes.txt", "text/plain", 5, -1, true},
		{"notes.txt", "text/plain", 6, 7, false},
		{"login.txt", "text/html; charset=utf-8", 0, 7, false},
		{"site.HTML", "text/html", 0, 7, true},
		{"large.txt", "text/plain", 0, 8, false},
		{"stream.txt", "text/plain", 0, -1, false},
	} {
		hops := 0
		tr := downloadTransport(func(r *http.Request) (*http.Response, error) {
			if r.Referer() != "" {
				t.Fatal("leaked referrer")
			}
			if _, ok := r.Context().Deadline(); !ok {
				t.Fatal("missing deadline")
			}
			body := "Ship it"
			if tc.name == "stream.txt" {
				body += "!"
			}
			res := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), ContentLength: tc.size, Header: http.Header{"Content-Type": {tc.kind}}}
			if hops < tc.redirects {
				res.StatusCode = 302
				res.Header.Set("Location", "/stored")
			}
			if hops > 0 && r.URL.Path != "/stored" {
				t.Fatal("bad redirect")
			}
			hops++
			return res, nil
		})
		file := download(t.Context(), tr, File{tc.name, "https://example.org/file?private=token"}, 7)
		if (file != nil) != tc.want {
			t.Fatalf("%+v", tc)
		}
		if file != nil {
			data, err := io.ReadAll(file)
			file.Close()
			if err != nil || string(data) != "Ship it" {
				t.Fatal(err)
			}
		}
	}
	for _, url := range []string{"http://127.0.0.1/file", "file:///tmp/file", "not a url", ""} {
		if file, err := (Plan{Source: "slack"}).Download(t.Context(), "", File{"notes", url}, 7); file != nil || err != nil {
			t.Fatal(url, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (Plan{Source: "slack"}).Download(ctx, "", File{"notes", "https://example.org"}, 7); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestDroppedDownload(t *testing.T) {
	tr := downloadTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: 7, Body: io.NopCloser(io.MultiReader(strings.NewReader("Ship"), iotest.ErrReader(io.ErrUnexpectedEOF)))}, nil
	})
	if file := download(t.Context(), tr, File{"notes.txt", "https://example.org"}, 7); file != nil {
		file.Close()
		t.Fatal("kept incomplete file")
	}
}
