package storage

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

// ServeDownload sends an authorized original as a binary attachment.
// Mount on GET, set any cache policy first and use a stable reader for
// this request. A read failure after headers aborts the transfer.
//
// The server's WriteTimeout limits how long the client can stop reading, not the whole
// transfer, which can take up to an hour.
func ServeDownload(w http.ResponseWriter, r *http.Request, name string, src io.ReadSeeker) {
	name = Filename(name)
	if name == "" || name == "." || name == ".." {
		name = "download"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	serve(w, r, "application/octet-stream", src)
}

// ServeMP4 streams an authorized, application-generated playback copy.
// Never use it for an untrusted original based on a media hint.
func ServeMP4(w http.ResponseWriter, r *http.Request, src io.ReadSeeker) {
	serve(w, r, "video/mp4", src)
}

// ServePNG sends an authorized, application-generated PNG inline.
// It has the same range and failure behavior as ServeDownload. Never
// use it for arbitrary uploads based on their filename or declared type.
func ServePNG(w http.ResponseWriter, r *http.Request, src io.ReadSeeker) {
	serve(w, r, "image/png", src)
}

// Preview serves an application-generated PNG or WebP from memory.
// It returns nil for an unrecognized or unreadable header. The caller must
// authorize access, keep data immutable and never pass arbitrary uploads.
func Preview(data []byte) http.HandlerFunc {
	decoder := loader(data)
	format := decoder.format
	if format != "png" && format != "webp" {
		return nil
	}
	cfg, err := decoder.config(bytes.NewReader(data))
	if err != nil || min(cfg.Width, cfg.Height) < 1 || !fits(cfg, pixelLimit(data, cfg.ColorModel, format)) {
		return nil
	}
	return func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, "image/"+format, bytes.NewReader(data))
	}
}

// Reject multipart and empty ranges before ServeContent can ignore them
// or emit a zero-length suffix with an inverted Content-Range.
var singleRange = regexp.MustCompile(`^bytes=([0-9]+-[0-9]*|-0*[1-9][0-9]*)$`)

func serve(w http.ResponseWriter, r *http.Request, media string, src io.ReadSeeker) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "private, no-store")
	}
	h.Set("Content-Type", media)
	if ranges := r.Header.Values("Range"); len(ranges) > 0 && (len(ranges) != 1 || !singleRange.MatchString(ranges[0])) {
		if size, err := src.Seek(0, io.SeekEnd); err == nil {
			h.Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
		}
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	body := &transfer{src: src}
	http.ServeContent(patient(w, r), r, "", time.Time{}, body)
	if body.failed {
		//grail:panic net/http requires ErrAbortHandler to terminate a partial response
		panic(http.ErrAbortHandler)
	}
}

// longestDownload is as long as one response can keep its connection.
const longestDownload = time.Hour

// patientWriter gives a client on a slow connection more time for as long as it keeps
// reading. The server's WriteTimeout would otherwise cut the whole file off, however
// steadily it arrives. A client that stops reading still loses its connection.
type patientWriter struct {
	http.ResponseWriter
	conn    *http.ResponseController
	idle    time.Duration
	last    time.Time // No download goes on past it.
	renewed time.Time
}

// patient leaves a server without a WriteTimeout alone.
func patient(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
	server, ok := r.Context().Value(http.ServerContextKey).(*http.Server)
	if !ok || server.WriteTimeout <= 0 {
		return w
	}
	idle := server.WriteTimeout
	return &patientWriter{ResponseWriter: w, conn: http.NewResponseController(w), idle: idle, last: time.Now().Add(max(idle, longestDownload))}
}

func (w *patientWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Write splits a large buffer, since the deadline can't move while a piece is being sent.
func (w *patientWriter) Write(p []byte) (int, error) {
	const piece = 32 << 10
	var sent int
	for len(p) > piece {
		n, err := w.write(p[:piece])
		sent += n
		if err != nil {
			return sent, err
		}
		p = p[piece:]
	}
	n, err := w.write(p)
	return sent + n, err
}

func (w *patientWriter) write(p []byte) (int, error) {
	if now := time.Now(); now.Sub(w.renewed) > w.idle/10 {
		end := now.Add(w.idle)
		if end.After(w.last) {
			end = w.last
		}
		_ = w.conn.SetWriteDeadline(end) // Without support for it the server's own limit stays.
		w.renewed = now
	}
	return w.ResponseWriter.Write(p)
}

// ServeContent includes range seek errors in responses and discards copy
// errors. Hide backend diagnostics and detect truncation after commitment.
type transfer struct {
	src       io.ReadSeeker
	pos, size int64
	failed    bool
}

func (b *transfer) Seek(offset int64, whence int) (int64, error) {
	pos, err := b.src.Seek(offset, whence)
	if err != nil {
		return 0, errors.New("attachment seek failed")
	}
	if whence == io.SeekEnd {
		b.size = pos - offset
	}
	b.pos = pos
	return pos, nil
}

func (b *transfer) Read(p []byte) (int, error) {
	n, err := b.src.Read(p)
	b.pos += int64(n)
	// io.Reader requires bare EOF. A joined error can include a failed read.
	if err != nil && (!errtree.Exact(err, io.EOF) || b.pos < b.size) {
		b.failed = true
	}
	return n, err
}
