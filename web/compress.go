package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

func compressible(mediaType string, size int) bool {
	kind, _, _ := strings.Cut(mediaType, ";")
	switch kind {
	case JSON, "application/javascript", "application/xml", "image/svg+xml":
	default:
		if !strings.HasPrefix(kind, "text/") && !strings.HasSuffix(kind, "+json") && !strings.HasSuffix(kind, "+xml") {
			return false
		}
	}
	return size >= 1024
}

// A writer holds most of a megabyte, so use it again.
var gzipWriters = sync.Pool{New: func() any {
	w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return w
}}

func gzipTo(out io.Writer, data []byte) error {
	w := gzipWriters.Get().(*gzip.Writer)
	defer gzipWriters.Put(w)
	w.Reset(out)
	if _, err := w.Write(data); err != nil {
		return err
	}
	return w.Close()
}

// compressAsset returns nil if the file is better sent as it is.
func compressAsset(mediaType string, body []byte) []byte {
	if !compressible(mediaType, len(body)) {
		return nil
	}
	var out bytes.Buffer
	if gzipTo(&out, body) != nil || out.Len() >= len(body) {
		return nil
	}
	return bytes.Clone(out.Bytes())
}

// gzipped prepares to serve a complete encoded file. A multipart range wrapper is not
// gzip.
func gzipped(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, *http.Request) {
	if r.Header.Get("Range") != "" {
		r = r.Clone(r.Context())
		r.Header.Del("Range")
	}
	return gzipWriter{w}, r
}

// Set the encoding only after ServeContent accepts the preconditions.
// A 412 has no compressed body and a 304 carries only the validator.
type gzipWriter struct{ http.ResponseWriter }

func (w gzipWriter) WriteHeader(status int) {
	if status == http.StatusOK {
		w.Header().Del("Accept-Ranges")
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.ResponseWriter.WriteHeader(status)
}

// An explicit coding overrides the wildcard. Identity remains a fallback
// unless the client excludes it or gives it an explicit preference.
func acceptedEncoding(lines []string) string {
	gz, identity, star := -1, -1, -1
	for _, line := range lines {
		for item := range strings.SplitSeq(line, ",") {
			name, q := parseRange(item)
			switch strings.ToLower(name) {
			case "gzip", "x-gzip":
				gz = max(gz, q)
			case "identity":
				identity = max(identity, q)
			case "*":
				star = max(star, q)
			}
		}
	}
	if gz < 0 {
		gz = star
	}
	if gz > 0 && gz >= identity {
		return "gzip"
	}
	if identity == 0 || identity < 0 && star == 0 {
		return ""
	}
	return "identity"
}

type sensitive struct{} // Marks the context of a request to SensitiveHTML.

// takesPrivateGzip also asks who started the request. Another site can make a browser load a
// page with a guess in its address, and measure the answer. A site can't change what the
// browser says about it, and an older browser says nothing.
func takesPrivateGzip(r *http.Request) bool {
	switch strings.Join(r.Header.Values("Sec-Fetch-Site"), ",") {
	case "same-origin", "none":
		return acceptedEncoding(r.Header.Values("Accept-Encoding")) == "gzip"
	}
	return false
}

// pack compresses a complete private response. It runs after every filter, since any of them
// can change Compress. PublicCache looks after its own.
func (b *buffer) pack() error {
	h := b.frozen
	if b.controller == nil || !b.controller.Compress || b.public || b.stream != nil {
		return nil
	}
	tag := h.Get("ETag")
	if b.status == http.StatusNotModified {
		// Nothing here says what kind of answer the browser kept, but its tag does.
		if weak := "W/" + tag; strings.HasPrefix(tag, `"`) && strings.Contains(strings.Join(b.controller.Request.Header.Values("If-None-Match"), ","), weak) {
			h.Set("ETag", weak)
			varyByGzip(h)
		}
		return nil
	}
	size := b.body.Len()
	if b.head && size == 0 {
		size, _ = strconv.Atoi(h.Get("Content-Length"))
	}
	if h.Get("Content-Encoding") != "" || hasTrailer(h) || !compressible(h.Get("Content-Type"), size) {
		return nil
	}
	varyByGzip(h)
	if b.status == http.StatusPartialContent {
		return nil
	}
	if strings.HasPrefix(tag, `"`) {
		h.Set("ETag", "W/"+tag) // It stands for the page and not for its bytes.
	}
	if !b.gzip {
		return nil
	}
	if b.head {
		// The length of the answer to a GET isn't known without the work.
		b.body.Reset()
		h.Del("Content-Length")
		h.Del("Accept-Ranges")
		return nil
	}
	var packed bytes.Buffer
	if err := gzipTo(&packed, b.body.Bytes()); err != nil {
		return err
	}
	if packed.Len() >= size {
		return nil
	}
	b.body = packed
	h.Set("Content-Encoding", "gzip")
	h.Set("Content-Length", strconv.Itoa(packed.Len()))
	h.Del("Accept-Ranges")
	return nil
}

func varyByGzip(h http.Header) {
	vary(h, "Accept-Encoding")
	vary(h, "Sec-Fetch-Site")
}

// A length would keep net/http from sending the trailer.
func hasTrailer(h http.Header) bool {
	for name := range h {
		if name == "Trailer" || strings.HasPrefix(name, http.TrailerPrefix) {
			return true
		}
	}
	return false
}
