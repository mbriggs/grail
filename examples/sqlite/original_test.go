package sqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/signed"
)

func privatePhoto(t *testing.T, handle http.HandlerFunc) (Photos, http.Handler, string, string) {
	t.Helper()
	a, b := photoShop(t)
	photo := a.upload(t, 32)
	photo.Filename = "tea.png"
	preview := a.attach(t, 1, photo)
	row, err := inventory.ProductPhotos.Find(t.Context(), a.DB, 1)
	if err != nil {
		t.Fatal(err)
	}
	links, err := signed.New[OriginalLink]("catalog.original", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	token, err := links.SignURL(OriginalLink{row.AccessToken}, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bucket/inventory/"+photo.key || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected object request", r.URL, r.Header)
		}
		if r.Method == "GET" && r.Header.Get("If-Match") != `"v1"` {
			t.Error("unpinned GET")
		}
		w.Header().Set("ETag", `"v1"`)
		handle(w, r)
	}))
	t.Cleanup(server.Close)
	mux := http.NewServeMux()
	mux.Handle("GET /originals/{token}", Originals{DB: a.DB, Links: links, Transport: server.Client().Transport, Bucket: server.URL + "/bucket/"})
	return b, mux, "/originals/" + token, strings.Replace(preview, "/photos/", "/originals/", 1)
}

func originalRequest(ctx context.Context, h http.Handler, method, link, span string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, method, link, nil)
	r.Header.Set("Authorization", "Bearer private")
	r.Header.Set("Cookie", "session=private")
	if span != "" {
		r.Header.Set("Range", span)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestPrivateOriginal(t *testing.T) {
	data := samplePNG(t, 32)
	calls := make(chan string, 20)
	_, h, link, preview := privatePhoto(t, func(w http.ResponseWriter, r *http.Request) {
		calls <- r.Method + r.Header.Get("Range")
		http.ServeContent(w, r, "original", time.Time{}, bytes.NewReader(data))
	})
	if w := originalRequest(t.Context(), h, "GET", preview, ""); w.Code != 404 || len(calls) != 0 {
		t.Fatal(w.Code, len(calls))
	}
	for _, tc := range []struct {
		method, span string
		fetch        string
		want         []byte
		status       int
	}{
		{method: "GET", span: "", status: 200, want: data, fetch: "GET"},
		{method: "HEAD", span: "", status: 200, want: nil, fetch: ""},
		{method: "GET", span: "bytes=19-21", status: 206, want: data[19:22], fetch: "GETbytes=19-21"},
		{method: "GET", span: "bytes=-2", status: 206, want: data[len(data)-2:], fetch: fmt.Sprintf("GETbytes=%d-%d", len(data)-2, len(data)-1)},
		{method: "GET", span: "bytes=2-999", status: 206, want: data[2:], fetch: fmt.Sprintf("GETbytes=2-%d", len(data)-1)},
		{method: "GET", span: "bytes=999-", status: 416, want: nil, fetch: ""},
		{method: "GET", span: "bytes=1-2,4-5", status: 416, want: nil, fetch: ""},
	} {
		w := originalRequest(t.Context(), h, tc.method, link, tc.span)
		if w.Code != tc.status || tc.status != 416 && !bytes.Equal(w.Body.Bytes(), tc.want) {
			t.Fatal(tc.span, w.Code, w.Header(), w.Body)
		}
		if tc.status == 206 && w.Header().Get("Content-Range") != "bytes "+strings.TrimPrefix(tc.fetch, "GETbytes=")+"/"+strconv.Itoa(len(data)) {
			t.Fatal("wrong response range", w.Header())
		}
		if tc.status != 416 && (w.Header().Get("Content-Disposition") != "attachment; filename=tea.png" || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("ETag") != "") {
			t.Fatal(w.Header())
		}
		if len(calls) == 0 || <-calls != "HEAD" {
			t.Fatal(tc.span, "missing metadata request")
		}
		if tc.fetch != "" && (len(calls) == 0 || <-calls != tc.fetch) || len(calls) != 0 {
			t.Fatal(tc.span, "unexpected fetch")
		}
	}
}

func TestOriginalFailures(t *testing.T) {
	for _, mode := range []string{"missing", "oversize", "weak", "changed", "disappeared", "wrong-tag", "ignored", "wrong-range", "truncated", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			_, h, link, _ := privatePhoto(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "HEAD" {
					if mode == "missing" {
						w.WriteHeader(404)
						return
					}
					size := 100
					if mode == "oversize" {
						size = photoLimit + 1
					}
					if mode == "weak" {
						w.Header().Set("ETag", `W/"v1"`)
					}
					w.Header().Set("Content-Length", strconv.Itoa(size))
					return
				}
				if mode == "oversize" || mode == "weak" {
					t.Error("unexpected GET")
				}
				switch mode {
				case "changed":
					w.WriteHeader(412)
					return
				case "disappeared":
					w.WriteHeader(404)
					return
				case "redirect":
					http.Redirect(w, r, "/private", http.StatusFound)
					return
				case "wrong-tag":
					w.Header().Set("ETag", `"v2"`)
				}
				w.Header().Set("Content-Length", "10")
				w.Header().Set("Content-Range", "bytes 0-9/100")
				if mode == "wrong-range" {
					w.Header().Set("Content-Range", "bytes 1-10/100")
				}
				if mode != "ignored" {
					w.WriteHeader(206)
				}
				testcases.WriteString(t, w, "secret")
				if mode != "truncated" {
					testcases.WriteString(t, w, "data")
				}
			})
			w := originalRequest(t.Context(), h, "GET", link, "bytes=0-9")
			want := 500
			if mode == "missing" || mode == "changed" || mode == "disappeared" {
				want = 404
			}
			if w.Code != want || strings.Contains(w.Body.String(), "secret") || w.Header().Get("Content-Disposition") != "" || w.Header().Get("Content-Range") != "" || w.Header().Get("Location") != "" {
				t.Fatal(w.Code, w.Header(), w.Body)
			}
		})
	}
}

func TestOriginalInFlight(t *testing.T) {
	for _, mode := range []string{"detach", "replace", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			started, release, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var gets atomic.Int32
			b, h, link, _ := privatePhoto(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "10")
				if r.Method == "HEAD" {
					return
				}
				if gets.Add(1) != 1 {
					t.Error("unexpected retry")
					return
				}
				defer close(stopped)
				testcases.WriteString(t, w, "secret")
				w.(http.Flusher).Flush()
				close(started)
				select {
				case <-release:
					testcases.WriteString(t, w, "data")
				case <-r.Context().Done():
				}
			})
			defer cancel()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- originalRequest(ctx, h, "GET", link, "") }()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case w := <-done:
				t.Fatal(w.Code, w.Body)
			}
			switch mode {
			case "detach":
				if _, err := inventory.ProductPhotos.Destroy(ctx, b.DB, 1); err != nil {
					t.Fatal(err)
				}
				close(release)
			case "replace":
				b.attach(t, 1, b.upload(t, 16))
				close(release)
			case "cancel":
				cancel()
			}
			select {
			case w := <-done:
				if mode != "cancel" && w.Code != 404 || mode == "cancel" && w.Body.Len() != 0 {
					t.Fatal(w.Code, w.Body)
				}
				if strings.Contains(w.Body.String(), "secret") || w.Header().Get("Content-Disposition") != "" {
					t.Fatal(w.Code, w.Body, w.Header())
				}
			case <-time.After(10 * time.Second):
				t.Fatal("download stalled")
			}
			select {
			case <-stopped:
			case <-time.After(10 * time.Second):
				t.Fatal("remote request still active")
			}
		})
	}
}

func TestRailsPrivateOriginal(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "active_support"
require "active_support/rails"
require "active_support/core_ext"
require "active_storage/service"
require "active_storage/errors"
require "active_storage/service/disk_service"
require "tmpdir"
require "json"
require "base64"
require "stringio"
Dir.mktmpdir do |root|
  disk = ActiveStorage::Service::DiskService.new(root: root)
  data = STDIN.binmode.read
  disk.upload("original", StringIO.new(data))
  parts = [disk.download("original"), disk.download_chunk("original", 19..21),
           disk.download_chunk("original", 19...22), disk.download_chunk("original", 2..999)]
  disk.delete("original")
  begin
    disk.download_chunk("original", 19..21)
    abort "missing key returned bytes"
  rescue ActiveStorage::FileNotFoundError
    puts JSON.generate(parts.map { |part| Base64.strict_encode64(part) })
  end
end`
	data := samplePNG(t, 32)
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-I"+root+"/activestorage/lib", "-e", ruby)
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	var parts [][]byte
	if err != nil || json.Unmarshal(out, &parts) != nil || len(parts) != 4 {
		t.Fatal(err, string(out))
	}
	var removed atomic.Bool
	_, h, link, _ := privatePhoto(t, func(w http.ResponseWriter, r *http.Request) {
		if removed.Load() {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "original", time.Time{}, bytes.NewReader(data))
	})
	for i, span := range []string{"", "bytes=19-21", "bytes=19-21", "bytes=2-999"} {
		w := originalRequest(t.Context(), h, "GET", link, span)
		if !bytes.Equal(w.Body.Bytes(), parts[i]) {
			t.Fatal(i, w.Code, w.Body)
		}
	}
	removed.Store(true)
	if w := originalRequest(t.Context(), h, "GET", link, "bytes=19-21"); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

type slowReader struct {
	*httptest.ResponseRecorder
	reading, resume chan struct{}
}

func (s slowReader) Write(data []byte) (int, error) {
	select {
	case s.reading <- struct{}{}:
	case <-s.resume:
	}
	<-s.resume
	return s.ResponseRecorder.Write(data)
}

// People on slow lines can't keep everyone else from their downloads.
func TestSlowReaders(t *testing.T) {
	_, h, link, _ := privatePhoto(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "4")
		testcases.WriteString(t, w, "data")
	})
	reading, resume := make(chan struct{}), make(chan struct{})
	var running sync.WaitGroup
	defer running.Wait()
	defer close(resume)
	for range 8 {
		running.Go(func() {
			h.ServeHTTP(slowReader{httptest.NewRecorder(), reading, resume}, httptest.NewRequestWithContext(t.Context(), "GET", link, nil))
		})
		select {
		case <-reading:
		case <-time.After(10 * time.Second):
			t.Fatal("a download waits for the slow ones")
		}
	}
	if w := originalRequest(t.Context(), h, "GET", link, ""); w.Code != 200 || w.Body.String() != "data" {
		t.Fatal(w.Code, w.Body)
	}
}
