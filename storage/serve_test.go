package storage_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/storage"
)

func download(t testing.TB, ranges ...string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	for _, span := range ranges {
		r.Header.Add("Range", span)
	}
	storage.ServeDownload(w, r, "é/\r\nfile.html", strings.NewReader("0123456789"))
	return w
}

func TestDownload(t *testing.T) {
	t.Parallel()
	w := download(t, "bytes=5-9")
	h := w.Header()
	disposition, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || params["filename"] != "é---file.html" || h.Get("Content-Type") != "application/octet-stream" ||
		h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || h.Get("Cache-Control") != "private, no-store" {
		t.Fatal(h, err)
	}
	if w.Code != 206 || w.Body.String() != "56789" || h.Get("Content-Range") != "bytes 5-9/10" {
		t.Fatal(w.Code, h, w.Body)
	}
	for _, spans := range [][]string{{"bytes=0-1", "bytes=2-3"}, {"bytes=-0"}, {"bytes="}, {"bytes=0-1,2-3"}} {
		if w := download(t, spans...); w.Code != 416 || w.Body.Len() != 0 || w.Header().Get("Content-Range") != "bytes */10" {
			t.Fatal(spans, w)
		}
	}
}

type brokenFile struct {
	*strings.Reader
}

func (f brokenFile) Seek(offset int64, whence int) (int64, error) {
	if offset == 5 {
		return 0, errors.New("private backend path")
	}
	if whence == io.SeekEnd {
		return 10, nil // source was truncated after its size was recorded
	}
	return f.Reader.Seek(offset, whence)
}

func TestInterruptedDownload(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	r.Header.Set("Range", "bytes=5-9")
	storage.ServeDownload(w, r, "file", brokenFile{strings.NewReader("abc")})
	if w.Code != 416 || strings.Contains(w.Body.String(), "private") {
		t.Fatal(w.Code, w.Body)
	}
	r.Header.Del("Range")
	assertAbort(t, r, brokenFile{strings.NewReader("abc")})
	assertAbort(t, r, failedFinalRead{strings.NewReader("abc")})
}

// The last read delivers all requested bytes and reports a backend failure.
type failedFinalRead struct{ *strings.Reader }

func (f failedFinalRead) Read(p []byte) (int, error) {
	n, err := f.Reader.Read(p)
	if f.Len() == 0 {
		return n, errors.Join(io.EOF, io.ErrUnexpectedEOF)
	}
	return n, err
}

func assertAbort(t *testing.T, r *http.Request, file io.ReadSeeker) {
	t.Helper()
	w := httptest.NewRecorder()
	defer func() {
		v := recover()
		if cause, ok := v.(error); !ok || !errtree.Exact(cause, http.ErrAbortHandler) || w.Code != 200 || w.Body.String() != "abc" {
			t.Fatalf("abort %v, status %d, body %q", v, w.Code, w.Body)
		}
	}()
	storage.ServeDownload(w, r, "file", file)
}

func TestRailsDownloadRanges(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "action_controller"
require "active_support/core_ext/numeric/bytes"
require "json"
module ActiveStorage
  def self.streaming_max_ranges = 1
  def self.streaming_chunk_max_size = 100.megabytes
end
require "active_storage/streaming"
class Probe
  include ActiveStorage::Streaming
  def byte_size = 10
  def download_chunk(range) = "0123456789"[range]
  def forced_disposition_for_serving = :attachment
  def content_type_for_serving = "application/octet-stream"
  def filename = self
  def sanitized = "file"
  def response = self
  def headers = (@headers ||= {})
  def head(status) = [Rack::Utils.status_code(status), ""]
  def send_data(data, status:, **) = [Rack::Utils.status_code(status), data]
  def run(span) = send_blob_byte_range_data(self, span)
end
puts JSON.generate(ARGV.map { |span| Probe.new.run(span) })`
	spans := []string{"bytes=5-9", "bytes=-2", "bytes=4-", "bytes=7-12", "bytes=10-", "bytes=1-2,4-5", "bytes=*/10", "bytes=", "bytes=-0"}
	var want [][]any
	for _, span := range spans {
		w := download(t, span)
		body := ""
		if w.Code == 206 {
			body = w.Body.String()
		}
		want = append(want, []any{w.Code, body})
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-I" + root + "/actionpack/lib", "-I" + root + "/activesupport/lib", "-I" + root + "/actionview/lib", "-I" + root + "/activestorage/app/controllers/concerns", "-e", ruby}
	out, err := testcases.Ruby(t.Context(), append(args, spans...)...).CombinedOutput()
	if err != nil || !bytes.Equal(bytes.TrimSpace(out), data) {
		t.Fatalf("Rails %s (%v), Grail %s", out, err, data)
	}
}
